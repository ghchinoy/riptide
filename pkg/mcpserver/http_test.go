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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/mcpkit/netsec"
	"github.com/ghchinoy/mcpkit/telemetry"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHTTPHandler_HealthzAndStreamableMCP(t *testing.T) {
	var logBuf syncBuffer
	srv, err := New(Config{
		Version:     "v0.4.0-test",
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      telemetry.NewCloudLoggingLogger(&logBuf, slog.LevelInfo),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.HTTPHandler(HTTPConfig{}))
	defer ts.Close()

	// 1. /healthz returns JSON liveness payload.
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
	}
	var health map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode /healthz JSON: %v", err)
	}
	if health["status"] != "ok" || health["mode"] != "orchestrator" {
		t.Errorf("unexpected /healthz body: %+v", health)
	}

	// 2. Streamable HTTP client connects to /mcp and invokes riptide_sessions_list.
	client := mcp.NewClient(&mcp.Implementation{Name: "http-test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp",
	}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect failed: %v", err)
	}
	defer func() { _ = cs.Close() }()

	tools := toolNames(t, cs)
	if len(tools) != 5 {
		t.Errorf("HTTP orchestrator tools = %v (count %d), want 5", tools, len(tools))
	}

	callRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_sessions_list",
		Arguments: map[string]any{"limit": 5},
	})
	if err != nil || callRes.IsError {
		t.Fatalf("HTTP riptide_sessions_list failed: err=%v isError=%v", err, callRes != nil && callRes.IsError)
	}

	// Verify telemetry records transport="streamable-http" (not stdio).
	if !strings.Contains(logBuf.String(), `"transport":"streamable-http"`) {
		t.Errorf("expected streamable-http transport in HTTP telemetry logs, got:\n%s", logBuf.String())
	}
}

func TestHTTPHandler_LegacySSEFallbackRouting(t *testing.T) {
	srv, err := New(Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.HTTPHandler(HTTPConfig{DisableRateLimit: true}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sse", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("X-Mcp-Force-Sse", "true")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /sse status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("GET /sse Content-Type = %q, want text/event-stream", ct)
	}
	if bufHdr := resp.Header.Get("X-Accel-Buffering"); bufHdr != "no" {
		t.Errorf("GET /sse X-Accel-Buffering = %q, want no", bufHdr)
	}

	// Read the initial SSE endpoint event line and cancel cleanly.
	reader := bufio.NewReader(resp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read first SSE line: %v", err)
	}
	if !strings.Contains(firstLine, "event: endpoint") {
		t.Errorf("first SSE line = %q, want event: endpoint", firstLine)
	}
	cancel()
}

func TestHTTPHandler_NetsecHardening(t *testing.T) {
	srv, err := New(Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	h := srv.HTTPHandler(HTTPConfig{
		MaxBodyBytes:     64,
		TrustedProxyHops: 1,
		RateLimiter:      netsec.NewIPRateLimiter(0.001, 2, 16),
	})

	// 1. Oversized body (> 64 bytes) is rejected by netsec.MaxBodyBytes.
	oversized := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"pad":"` + strings.Repeat("a", 128) + `"}}`
	req1 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(oversized))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Accept", "application/json, text/event-stream")
	req1.RemoteAddr = "10.0.0.1:12345"
	req1.Header.Set("X-Forwarded-For", "203.0.113.10")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code == http.StatusOK {
		t.Errorf("expected oversized body to be rejected, got 200: %s", rec1.Body.String())
	}

	// 2. Right-to-left TRUSTED_PROXY_HOPS=1 prevents spoofed leftmost X-Forwarded-For bypass.
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for i, spoofedLeft := range []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.RemoteAddr = "10.0.0.1:40000"
		// Rightmost hop is always the same real client IP 198.51.100.5.
		req.Header.Set("X-Forwarded-For", spoofedLeft+", 198.51.100.5")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if i < 2 && rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d unexpectedly rate-limited", i+1)
		}
		if i == 2 && rec.Code != http.StatusTooManyRequests {
			t.Errorf("3rd request with spoofed leftmost XFF status = %d, want 429", rec.Code)
		}
	}

	// 3. CrossOriginProtection rejects cross-site browser POST requests with 403 Forbidden.
	csrfReq := httptest.NewRequest(http.MethodPost, "http://localhost:8084/mcp", bytes.NewReader(body))
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfReq.RemoteAddr = "10.0.0.1:40001"
	csrfReq.Header.Set("X-Forwarded-For", "198.51.100.99")
	csrfRec := httptest.NewRecorder()
	h.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Errorf("cross-site POST status = %d, want 403 Forbidden", csrfRec.Code)
	}
}

func TestHTTPHandler_AuthScopeMatrixAndStdioBypass(t *testing.T) {
	sessionsDir := t.TempDir()
	verifier := func(_ context.Context, token string, _ *http.Request) (*sdkauth.TokenInfo, error) {
		switch token {
		case "read-only-token":
			return &sdkauth.TokenInfo{UserID: "reader", Scopes: []string{ScopeRead}, Expiration: time.Now().Add(time.Hour)}, nil
		case "exec-only-token":
			return &sdkauth.TokenInfo{UserID: "executor", Scopes: []string{ScopeExec}, Expiration: time.Now().Add(time.Hour)}, nil
		case "admin-token":
			return &sdkauth.TokenInfo{UserID: "admin", Scopes: []string{ScopeRead, ScopeExec}, Expiration: time.Now().Add(time.Hour)}, nil
		default:
			return nil, errors.New("invalid bearer token")
		}
	}

	srv, err := New(Config{
		Mode:              ModeFull,
		SessionsDir:       sessionsDir,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		RequireAuthScopes: true,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.HTTPHandler(HTTPConfig{
		DisableRateLimit:    true,
		TokenVerifier:       verifier,
		ResourceMetadataURL: "https://riptide.example/.well-known/oauth-protected-resource",
	}))
	defer ts.Close()

	// 1. Missing bearer token receives 401 with RFC 9728 WWW-Authenticate header.
	unauthReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	unauthReq.Header.Set("Content-Type", "application/json")
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth POST /mcp: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
	}
	if wwwAuth := unauthResp.Header.Get("WWW-Authenticate"); !strings.Contains(wwwAuth, "resource_metadata=") {
		t.Errorf("WWW-Authenticate = %q, want resource_metadata parameter", wwwAuth)
	}

	connectWithToken := func(tok string) *mcp.ClientSession {
		t.Helper()
		httpClient := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				req := r.Clone(r.Context())
				req.Header.Set("Authorization", "Bearer "+tok)
				return http.DefaultTransport.RoundTrip(req)
			}),
		}
		c := mcp.NewClient(&mcp.Implementation{Name: "auth-client", Version: "1.0.0"}, nil)
		cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   ts.URL + "/mcp",
			HTTPClient: httpClient,
		}, nil)
		if err != nil {
			t.Fatalf("connect with token %q failed: %v", tok, err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}

	// 2. read-only token: riptide_sessions_list allowed, riptide_run & browser_close denied.
	readCS := connectWithToken("read-only-token")
	res, err := readCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "riptide_sessions_list"})
	if err != nil || res.IsError {
		t.Fatalf("read-only token denied on riptide_sessions_list: err=%v text=%q", err, extractJSONText(t, res))
	}
	deniedExec, err := readCS.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": "nonexistent"},
	})
	if err != nil || !deniedExec.IsError || !strings.Contains(extractJSONText(t, deniedExec), ScopeExec) {
		t.Fatalf("expected Permission Denied requiring %q, got err=%v isError=%v text=%q",
			ScopeExec, err, deniedExec != nil && deniedExec.IsError, extractJSONText(t, deniedExec))
	}

	// 3. exec-only token: riptide_sessions_list denied, browser_close reaches handler cleanly.
	execCS := connectWithToken("exec-only-token")
	deniedRead, err := execCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "riptide_sessions_list"})
	if err != nil || !deniedRead.IsError || !strings.Contains(extractJSONText(t, deniedRead), ScopeRead) {
		t.Fatalf("expected Permission Denied requiring %q, got err=%v isError=%v text=%q",
			ScopeRead, err, deniedRead != nil && deniedRead.IsError, extractJSONText(t, deniedRead))
	}
	allowedExec, err := execCS.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": "nonexistent"},
	})
	if err != nil || allowedExec.IsError {
		t.Fatalf("exec-only token denied on browser_close: err=%v text=%q", err, extractJSONText(t, allowedExec))
	}

	// 4. admin token (both scopes): both read and exec tools succeed.
	adminCS := connectWithToken("admin-token")
	if r, err := adminCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "riptide_sessions_list"}); err != nil || r.IsError {
		t.Fatalf("admin token failed on riptide_sessions_list: err=%v", err)
	}
	if r, err := adminCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "browser_close", Arguments: map[string]any{"handle_id": "none"}}); err != nil || r.IsError {
		t.Fatalf("admin token failed on browser_close: err=%v", err)
	}

	// 5. Stdio transport bypasses OAuth scope checks even when RequireAuthScopes=true.
	_, stdioCS := connectInMemory(t, Config{
		Mode:              ModeFull,
		SessionsDir:       sessionsDir,
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		RequireAuthScopes: true,
	})
	if r, err := stdioCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "riptide_sessions_list"}); err != nil || r.IsError {
		t.Fatalf("stdio bypass failed on riptide_sessions_list: err=%v isError=%v", err, r != nil && r.IsError)
	}
	if r, err := stdioCS.CallTool(context.Background(), &mcp.CallToolParams{Name: "browser_close", Arguments: map[string]any{"handle_id": "none"}}); err != nil || r.IsError {
		t.Fatalf("stdio bypass failed on browser_close: err=%v isError=%v", err, r != nil && r.IsError)
	}
}

func TestHTTPHandler_CancellationPropagation(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	testDone := make(chan struct{})
	defer close(testDone)

	srv, err := New(Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Hooks: telemetry.ServerHooks{
			MCPMiddleware: func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
					if method == "tools/call" {
						close(started)
						select {
						case <-ctx.Done():
							close(canceled)
							return nil, ctx.Err()
						case <-testDone:
							return nil, errors.New("test ended before cancellation propagated")
						}
					}
					return next(ctx, method, req)
				}
			},
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv.HTTPHandler(HTTPConfig{DisableRateLimit: true}))
	defer ts.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "cancel-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: ts.URL + "/mcp",
	}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect failed: %v", err)
	}
	defer func() { _ = cs.Close() }()

	reqCtx, cancelReq := context.WithCancel(context.Background())
	callDone := make(chan error, 1)
	go func() {
		_, callErr := cs.CallTool(reqCtx, &mcp.CallToolParams{
			Name:      "riptide_sessions_list",
			Arguments: map[string]any{},
		})
		callDone <- callErr
	}()

	select {
	case <-started:
	case callErr := <-callDone:
		t.Fatalf("CallTool exited before starting handler: %v", callErr)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for HTTP tool handler to start")
	}

	cancelReq()

	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("server-side MCP tool context was not canceled after HTTP client disconnect")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReapIdleHandlesAndHandleCap(t *testing.T) {
	srv, err := New(Config{
		Mode:                 ModeDriver,
		SessionsDir:          t.TempDir(),
		Logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		MaxBrowserHandles:    1,
		BrowserHandleIdleTTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	now := time.Now()
	staleClosed := false
	freshClosed := false
	srv.handles["stale"] = &browserHandle{
		id:        "stale",
		lastUsed:  now.Add(-10 * time.Minute),
		ctxCancel: func() { staleClosed = true },
	}
	srv.handles["fresh"] = &browserHandle{
		id:        "fresh",
		lastUsed:  now.Add(-1 * time.Minute),
		ctxCancel: func() { freshClosed = true },
	}

	evicted := srv.reapIdleHandles(now)
	if evicted != 1 {
		t.Fatalf("reapIdleHandles evicted %d, want 1", evicted)
	}
	if !staleClosed {
		t.Error("expected stale handle to be closed")
	}
	if freshClosed {
		t.Error("expected fresh handle to remain open")
	}

	// With MaxBrowserHandles=1 and "fresh" still active, browser_open must fail fast before launching Chrome.
	_, _, openErr := srv.handleBrowserOpen(context.Background(), nil, browserOpenInput{URL: "https://example.com"})
	if openErr == nil || !strings.Contains(openErr.Error(), "maximum concurrent browser handles (1) reached") {
		t.Errorf("handleBrowserOpen at cap err = %v, want max handles error", openErr)
	}
}

func TestServeHTTP_GracefulShutdown(t *testing.T) {
	srv, err := New(Config{
		Mode:                 ModeOrchestrator,
		SessionsDir:          t.TempDir(),
		Logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		BrowserHandleIdleTTL: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.ServeHTTP(ctx, HTTPConfig{ListenAddr: "127.0.0.1:0"})
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHTTP shutdown returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHTTP did not shut down cleanly after context cancellation")
	}
}
