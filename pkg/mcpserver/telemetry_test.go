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
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/ghchinoy/riptide/internal/testfixtures"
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
	var hookTransport string
	var hookProtoVer string
	hooks := telemetry.ServerHooks{
		MCPMiddleware: func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				hookMu.Lock()
				hookMethods = append(hookMethods, method)
				if method == "tools/call" {
					hookTransport = telemetry.TransportFromContext(ctx)
					hookProtoVer = telemetry.ProtocolVersionFromContext(ctx)
				}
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
	gotHookTransport := hookTransport
	gotHookProtoVer := hookProtoVer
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
	if gotHookTransport != TransportStdio {
		t.Errorf("ServerHooks.MCPMiddleware saw transport=%q, want %q", gotHookTransport, TransportStdio)
	}
	if gotHookProtoVer == "" {
		t.Error("ServerHooks.MCPMiddleware saw empty protocol_version")
	}
}

func TestStdioSubprocess_StdoutHygieneAndStderrJSONTelemetry(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary stdio hygiene test in -short mode")
	}

	binPath := buildRiptideTestBinary(t)
	sessionsDir := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "mcp", "--sessions-dir", sessionsDir)
	cmd.Env = append(os.Environ(),
		"LOG_FORMAT=json",
		"K_SERVICE=test-svc",
	)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe failed: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("Start(riptide mcp) failed: %v", err)
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	readLine := func() string {
		t.Helper()
		if !scanner.Scan() {
			t.Fatalf("unexpected EOF reading stdout (err=%v)\nstderr:\n%s", scanner.Err(), stderr.String())
		}
		return scanner.Text()
	}

	var stdoutLines []string
	// Step 1: initialize handshake.
	if _, err := io.WriteString(stdinPipe, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"hygiene-client","version":"2.3.4"}}}`+"\n"); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	stdoutLines = append(stdoutLines, readLine())

	// Step 2: initialized notification + successful tools/call (id=2).
	if _, err := io.WriteString(stdinPipe,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"riptide_sessions_list","arguments":{"limit":5}}}`+"\n",
	); err != nil {
		t.Fatalf("write tools/call id=2: %v", err)
	}
	stdoutLines = append(stdoutLines, readLine())

	// Step 3: failing tools/call (id=3).
	if _, err := io.WriteString(stdinPipe, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"riptide_run","arguments":{}}}`+"\n"); err != nil {
		t.Fatalf("write tools/call id=3: %v", err)
	}
	stdoutLines = append(stdoutLines, readLine())

	// Close stdin cleanly and ensure no stray non-JSON-RPC lines follow on stdout.
	_ = stdinPipe.Close()
	for scanner.Scan() {
		if extra := strings.TrimSpace(scanner.Text()); extra != "" {
			stdoutLines = append(stdoutLines, extra)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("stdout scanner error: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("riptide mcp exited with error: %v\nstdout:\n%s\nstderr:\n%s", err, strings.Join(stdoutLines, "\n"), stderr.String())
	}

	// 1. Every single non-empty line on stdout MUST be a pure JSON-RPC 2.0 frame.
	if len(stdoutLines) != 3 {
		t.Fatalf("expected 3 JSON-RPC response frames on stdout, got %d:\n%s", len(stdoutLines), strings.Join(stdoutLines, "\n"))
	}
	seenIDs := map[int]bool{}
	for i, line := range stdoutLines {
		var frame map[string]any
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			t.Fatalf("stdout line %d is not valid JSON (possible log pollution): %q: %v", i, line, err)
		}
		if frame["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line %d is not a JSON-RPC 2.0 frame: %+v", i, frame)
		}
		if id, ok := frame["id"].(float64); ok {
			seenIDs[int(id)] = true
		}
		if _, leakedEvent := frame["event"]; leakedEvent {
			t.Fatalf("telemetry event leaked onto stdout: %+v", frame)
		}
	}
	for _, wantID := range []int{1, 2, 3} {
		if !seenIDs[wantID] {
			t.Errorf("missing JSON-RPC response id=%d on stdout; seen=%v", wantID, seenIDs)
		}
	}

	// 2. stderr MUST receive structured Cloud Logging JSON telemetry records.
	var successRec, errorRec map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stderr.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("stderr line is not valid Cloud Logging JSON under LOG_FORMAT=json + K_SERVICE: %q: %v", line, err)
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
		t.Fatalf("missing stderr telemetry record for riptide_sessions_list; stderr:\n%s", stderr.String())
	}
	if successRec["transport"] != TransportStdio ||
		successRec["client_name"] != "hygiene-client" ||
		successRec["client_version"] != "2.3.4" ||
		successRec["protocol_version"] != "2025-03-26" ||
		successRec["severity"] != "INFO" ||
		successRec["is_error"] != false ||
		successRec["ok"] != true {
		t.Errorf("unexpected stderr success telemetry record: %+v", successRec)
	}
	if _, ok := successRec["duration_us"].(float64); !ok {
		t.Errorf("expected numeric duration_us on stderr success record: %+v", successRec)
	}

	if errorRec == nil {
		t.Fatalf("missing stderr telemetry record for failing riptide_run; stderr:\n%s", stderr.String())
	}
	if errorRec["severity"] != "WARNING" || errorRec["is_error"] != true || errorRec["ok"] != false {
		t.Errorf("unexpected stderr error telemetry record: %+v", errorRec)
	}
}

func TestMCPTelemetry_NoSecretLeakInLogs_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome telemetry secret-redaction test in -short mode")
	}

	const rawSecret = "ultra-secret-telemetry-token-987654"
	t.Setenv("TEST_TELEMETRY_SECRET", rawSecret)

	ts := httptest.NewServer(testfixtures.WebMCPHandler())
	defer ts.Close()

	var logBuf syncBuffer
	logger := telemetry.NewCloudLoggingLogger(&logBuf, slog.LevelInfo)
	_, cs := connectInMemory(t, Config{
		Mode:        ModeDriver,
		SessionsDir: t.TempDir(),
		Logger:      logger,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	openRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_open",
		Arguments: map[string]any{
			"url":                ts.URL,
			"width":              800,
			"height":             600,
			"include_screenshot": false,
			"secret_envs":        []string{"API_KEY=TEST_TELEMETRY_SECRET"},
		},
	})
	if err != nil || openRes.IsError {
		t.Fatalf("browser_open failed: err=%v isError=%v", err, openRes != nil && openRes.IsError)
	}
	var snap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, openRes)), &snap); err != nil {
		t.Fatalf("Unmarshal(openSnap) failed: %v", err)
	}

	actRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           snap.HandleID,
			"action":              "webmcp_execute_tool",
			"expected_capture_id": snap.CaptureID,
			"include_screenshot":  false,
			"args": map[string]any{
				"name": "add_badge",
				"args": map[string]any{"label": "Key {{secret:API_KEY}}"},
			},
		},
	})
	if err != nil || actRes.IsError {
		t.Fatalf("browser_act failed: err=%v isError=%v", err, actRes != nil && actRes.IsError)
	}

	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": snap.HandleID},
	})

	logs := logBuf.String()
	if strings.Contains(logs, rawSecret) {
		t.Fatalf("raw secret leaked into MCP telemetry logs:\n%s", logs)
	}
	if !strings.Contains(logs, `"tool":"browser_act"`) || !strings.Contains(logs, `"event":"mcp_request_completed"`) {
		t.Errorf("expected mcp_request_completed telemetry for browser_act, got:\n%s", logs)
	}
}
