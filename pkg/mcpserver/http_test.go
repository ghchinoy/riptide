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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/mcpkit/netsec"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHTTPHandler_HealthzAndStreamableMCP(t *testing.T) {
	srv, err := New(Config{
		Version:     "v0.4.0-test",
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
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
	defer resp.Body.Close()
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
	defer cs.Close()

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
}

func TestHTTPHandler_RateLimitAndMaxBodyBytes(t *testing.T) {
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
		MaxBodyBytes: 64,
		RateLimiter:  netsec.NewIPRateLimiter(0.001, 2, 16),
	})

	// 1. Oversized body (> 64 bytes) is rejected by netsec.MaxBodyBytes.
	oversized := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"pad":"` + strings.Repeat("a", 128) + `"}}`
	req1 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(oversized))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Accept", "application/json, text/event-stream")
	req1.RemoteAddr = "203.0.113.10:12345"
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code == http.StatusOK {
		t.Errorf("expected oversized body to be rejected, got 200: %s", rec1.Body.String())
	}

	// 2. Burst of 2 allowed, 3rd request from same IP receives 429 Too Many Requests.
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.RemoteAddr = "198.51.100.5:40000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d unexpectedly rate-limited", i+1)
		}
	}
	req3 := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Accept", "application/json, text/event-stream")
	req3.RemoteAddr = "198.51.100.5:40000"
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Errorf("3rd burst request status = %d, want 429", rec3.Code)
	}
}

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
