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
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestNewStdioLogger_RespectsWriterAndFormat(t *testing.T) {
	t.Run("text_default", func(t *testing.T) {
		t.Setenv("K_SERVICE", "")
		t.Setenv("LOG_FORMAT", "")
		var buf bytes.Buffer
		logger := NewStdioLogger(&buf)
		logger.Info("hello stdio", "k", "v")
		out := buf.String()
		if !strings.Contains(out, "msg=\"hello stdio\"") || !strings.Contains(out, "k=v") {
			t.Errorf("unexpected text log output: %q", out)
		}
	})

	t.Run("json_via_LOG_FORMAT", func(t *testing.T) {
		t.Setenv("K_SERVICE", "")
		t.Setenv("LOG_FORMAT", "json")
		var buf bytes.Buffer
		logger := NewStdioLogger(&buf)
		logger.Info("json event", "tool", "riptide_sessions_list")

		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatalf("expected valid Cloud Logging JSON, got %q: %v", buf.String(), err)
		}
		if rec["severity"] != "INFO" || rec["message"] != "json event" || rec["tool"] != "riptide_sessions_list" {
			t.Errorf("unexpected JSON record: %+v", rec)
		}
	})

	t.Run("json_via_K_SERVICE", func(t *testing.T) {
		t.Setenv("K_SERVICE", "riptide-mcp")
		t.Setenv("LOG_FORMAT", "")
		var buf bytes.Buffer
		logger := NewStdioLogger(&buf)
		logger.Warn("warn event")

		var rec map[string]any
		if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
			t.Fatalf("expected valid Cloud Logging JSON under K_SERVICE, got %q: %v", buf.String(), err)
		}
		if rec["severity"] != "WARNING" || rec["message"] != "warn event" {
			t.Errorf("unexpected JSON record: %+v", rec)
		}
	})
}

func TestMCPTelemetryMiddleware_EmitsCanonicalEventsAndRunsHooks(t *testing.T) {
	var logBuf syncBuffer
	logger := telemetry.NewCloudLoggingLogger(&logBuf, slog.LevelInfo)

	var hookMu sync.Mutex
	var hookMethods []string
	hooks := telemetry.ServerHooks{
		MCPMiddleware: func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				hookMu.Lock()
				hookMethods = append(hookMethods, method)
				hookMu.Unlock()
				return next(ctx, method, req)
			}
		},
	}

	_, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		Logger:      logger,
		Hooks:       hooks,
	})

	// 1. Successful tool call.
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_sessions_list",
		Arguments: map[string]any{"limit": 5},
	})
	if err != nil || res.IsError {
		t.Fatalf("riptide_sessions_list failed: err=%v isError=%v", err, res != nil && res.IsError)
	}

	// 2. Failing tool call (returns IsError=true).
	errRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_run",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("riptide_run RPC error: %v", err)
	}
	if !errRes.IsError {
		t.Fatal("expected riptide_run with empty args to return IsError=true")
	}

	// Parse emitted Cloud Logging JSON lines.
	var successRec, errorRec map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		// StatelessServerLogger should suppress go-sdk session connect INFO noise.
		if msg, _ := rec["message"].(string); strings.Contains(msg, "server connecting") {
			t.Errorf("unexpected go-sdk INFO chatter in log: %+v", rec)
		}
		if rec["event"] != "mcp_request_completed" || rec["method"] != "tools/call" {
			continue
		}
		switch rec["tool"] {
		case "riptide_sessions_list":
			successRec = rec
		case "riptide_run":
			errorRec = rec
		}
	}

	if successRec == nil {
		t.Fatalf("missing mcp_request_completed record for riptide_sessions_list; logs:\n%s", logBuf.String())
	}
	if successRec["transport"] != TransportStdio {
		t.Errorf("success transport = %v, want %q", successRec["transport"], TransportStdio)
	}
	if successRec["client_name"] != "test-client" || successRec["client_version"] != "1.0.0" {
		t.Errorf("success client info = (%v, %v), want (test-client, 1.0.0)", successRec["client_name"], successRec["client_version"])
	}
	if protoVer, _ := successRec["protocol_version"].(string); protoVer == "" {
		t.Errorf("expected non-empty protocol_version in telemetry record: %+v", successRec)
	}
	if successRec["is_error"] != false || successRec["ok"] != true || successRec["severity"] != "INFO" {
		t.Errorf("unexpected success status fields: %+v", successRec)
	}
	if _, ok := successRec["duration_us"].(float64); !ok {
		t.Errorf("expected numeric duration_us in telemetry record: %+v", successRec)
	}

	if errorRec == nil {
		t.Fatalf("missing mcp_request_completed record for riptide_run; logs:\n%s", logBuf.String())
	}
	if errorRec["is_error"] != true || errorRec["ok"] != false || errorRec["severity"] != "WARNING" {
		t.Errorf("unexpected error status fields: %+v", errorRec)
	}

	hookMu.Lock()
	gotHooks := append([]string(nil), hookMethods...)
	hookMu.Unlock()
	foundCallTool := false
	for _, m := range gotHooks {
		if m == "tools/call" {
			foundCallTool = true
			break
		}
	}
	if !foundCallTool {
		t.Errorf("ServerHooks.MCPMiddleware did not observe tools/call; got methods %v", gotHooks)
	}
}
