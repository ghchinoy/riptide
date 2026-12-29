// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/ghchinoy/mcpkit/netsec"
	"github.com/ghchinoy/mcpkit/transport"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// DefaultHTTPListenAddr is the safe loopback default for `riptide mcp --transport http`.
	DefaultHTTPListenAddr = "127.0.0.1:8084"

	// DefaultHTTPMaxBrowserHandles bounds concurrent Mode B Chrome instances in HTTP mode.
	DefaultHTTPMaxBrowserHandles = 8

	// DefaultHTTPBrowserIdleTTL evicts abandoned Mode B browser handles in HTTP mode.
	DefaultHTTPBrowserIdleTTL = 15 * time.Minute
)

// HTTPConfig configures the dual-transport HTTP MCP listener powered by
// mcpkit/transport and mcpkit/netsec.
type HTTPConfig struct {
	// ListenAddr is the TCP address to bind (default "127.0.0.1:8084").
	ListenAddr string

	// TrustedProxyHops sets right-to-left X-Forwarded-For hop extraction for
	// rate limiting and request logging (0 = ignore X-Forwarded-For, use RemoteAddr).
	TrustedProxyHops int

	// TraceProjectID optionally overrides the GCP project used to format
	// logging.googleapis.com/trace (defaults to Config.GoogleProject).
	TraceProjectID string

	// StreamKeepAlive sets the SSE comment heartbeat interval (default 25s).
	StreamKeepAlive time.Duration

	// MaxBodyBytes caps MCP JSON-RPC request bodies (default 4 MiB).
	MaxBodyBytes int64

	// RateLimiter optionally overrides the per-IP MCP ingress limiter
	// (defaults to netsec.DefaultRateLimiters().MCP).
	RateLimiter *netsec.IPRateLimiter

	// DisableRateLimit turns off per-IP rate limiting when true.
	DisableRateLimit bool

	// TokenVerifier optionally protects /mcp and /sse with OAuth Bearer token
	// verification via go-sdk/auth.RequireBearerToken. When set alongside
	// Config.RequireAuthScopes=true, verified TokenInfo.Scopes govern
	// riptide:read and riptide:exec tool access.
	TokenVerifier sdkauth.TokenVerifier

	// ResourceMetadataURL optionally populates RFC 9728 resource_metadata in
	// WWW-Authenticate challenges when TokenVerifier rejects a request.
	ResourceMetadataURL string
}

// HTTPHandler returns an http.Handler mounting Riptide's MCP server on /mcp
// and /sse using mcpkit/transport.Multiplexer (stateless Streamable HTTP +
// legacy SSE fallback), hardened with netsec.MaxBodyBytes, netsec.IPRateLimiter,
// http.CrossOriginProtection, and optional ServerHooks.HTTPMiddleware, plus a
// /healthz liveness endpoint.
func (s *Server) HTTPHandler(hcfg HTTPConfig) http.Handler {
	hops := hcfg.TrustedProxyHops
	if hops < 0 {
		hops = 0
	}
	traceProj := hcfg.TraceProjectID
	if traceProj == "" {
		traceProj = s.cfg.GoogleProject
	}
	maxBody := hcfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = netsec.DefaultMaxMCPRequestBodyBytes
	}

	mcpMux := transport.NewMultiplexer(
		func(*http.Request) *mcp.Server { return s.mcp },
		&transport.MultiplexerOptions{
			Logger:           s.logger,
			TrustedProxyHops: hops,
			TraceProjectID:   traceProj,
			StreamKeepAlive:  hcfg.StreamKeepAlive,
		},
	)

	var secured http.Handler = netsec.MaxBodyBytes(maxBody)(mcpMux)
	if hcfg.TokenVerifier != nil {
		secured = sdkauth.RequireBearerToken(hcfg.TokenVerifier, &sdkauth.RequireBearerTokenOptions{
			ResourceMetadataURL: hcfg.ResourceMetadataURL,
		})(secured)
	}
	if !hcfg.DisableRateLimit {
		limiter := hcfg.RateLimiter
		if limiter == nil {
			limiter = netsec.DefaultRateLimiters().MCP
		}
		secured = limiter.Middleware("mcp", 5, netsec.WithTrustedProxyHops(hops))(secured)
	}
	secured = http.NewCrossOriginProtection().Handler(secured)
	if s.cfg.Hooks.HTTPMiddleware != nil {
		secured = s.cfg.Hooks.HTTPMiddleware(secured)
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", secured)
	mux.Handle("/sse", secured)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"name":    "riptide",
			"version": s.cfg.Version,
			"mode":    string(s.cfg.Mode),
		})
	})
	return mux
}

// ServeHTTP starts the dual-transport HTTP MCP server using
// transport.NewHTTPServer (WriteTimeout: 0) and blocks until ctx is canceled or
// the server fails. When BrowserHandleIdleTTL is configured, a background reaper
// periodically closes idle Mode B browser handles.
func (s *Server) ServeHTTP(ctx context.Context, hcfg HTTPConfig) error {
	defer s.Close()

	addr := hcfg.ListenAddr
	if addr == "" {
		addr = DefaultHTTPListenAddr
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	reaperDone := make(chan struct{})
	if s.cfg.BrowserHandleIdleTTL > 0 {
		interval := s.cfg.BrowserHandleIdleTTL / 2
		if interval < time.Second {
			interval = time.Second
		}
		if interval > time.Minute {
			interval = time.Minute
		}
		go func() {
			defer close(reaperDone)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case now := <-ticker.C:
					if evicted := s.reapIdleHandles(now); evicted > 0 {
						s.logger.Info("reaped idle Mode B browser handles", "evicted", evicted)
					}
				}
			}
		}()
	} else {
		close(reaperDone)
	}

	httpSrv := transport.NewHTTPServer(addr, s.HTTPHandler(hcfg))
	s.logger.Info("riptide MCP HTTP server listening",
		"addr", ln.Addr().String(),
		"mode", string(s.cfg.Mode),
		"endpoints", []string{"/mcp", "/sse", "/healthz"},
	)

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		<-reaperDone
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		<-reaperDone
		return <-errCh
	}
}
