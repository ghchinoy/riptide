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
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/riptide/internal/testfixtures"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func buildRiptideTestBinary(t *testing.T) string {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "riptide")
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build riptide failed: %v\n%s", err, string(out))
	}
	return binPath
}

func connectStdioSubprocess(t *testing.T, binPath string, extraArgs ...string) *mcp.ClientSession {
	t.Helper()
	args := append([]string{"mcp"}, extraArgs...)
	cmd := exec.Command(binPath, args...)
	// Keep subprocess stderr visible on test failures without touching stdout.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	transport := &mcp.CommandTransport{
		Command:           cmd,
		TerminateDuration: 3 * time.Second,
		MaxLineLength:     32 * 1024 * 1024,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)

	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-stdio-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatalf("connect stdio subprocess (%v) failed: %v\nstderr:\n%s", args, err, stderr.String())
	}
	t.Cleanup(func() {
		if closeErr := cs.Close(); closeErr != nil {
			t.Logf("close stdio client warning: %v", closeErr)
		}
		if t.Failed() && stderr.Len() > 0 {
			t.Logf("subprocess stderr:\n%s", stderr.String())
		}
	})
	return cs
}

func TestModeA_RiptideRun_Validation(t *testing.T) {
	_, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		// Intentionally empty GoogleProject to verify fail-fast validation.
	})
	ctx := context.Background()

	cases := []struct {
		name       string
		args       map[string]any
		wantSubstr string
	}{
		{
			name:       "neither prompt nor feature",
			args:       map[string]any{},
			wantSubstr: "provide exactly one of prompt or feature",
		},
		{
			name:       "both prompt and feature",
			args:       map[string]any{"prompt": "hi", "feature": "foo.feature"},
			wantSubstr: "provide exactly one of prompt or feature",
		},
		{
			name:       "missing google project",
			args:       map[string]any{"prompt": "Check example.com"},
			wantSubstr: "GOOGLE_CLOUD_PROJECT",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := cs.CallTool(ctx, &mcp.CallToolParams{
				Name:      "riptide_run",
				Arguments: tc.args,
			})
			if err != nil {
				t.Fatalf("CallTool(riptide_run) RPC error: %v", err)
			}
			txt := extractJSONText(t, res)
			if !res.IsError || !strings.Contains(txt, tc.wantSubstr) {
				t.Errorf("riptide_run(%s) = (isError=%v, text=%q), want error containing %q",
					tc.name, res.IsError, txt, tc.wantSubstr)
			}
		})
	}
}

func TestStdioSubprocess_ModeFlags(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary stdio test in -short mode")
	}
	binPath := buildRiptideTestBinary(t)

	orchCS := connectStdioSubprocess(t, binPath, "--mode", "orchestrator")
	if got := toolNames(t, orchCS); len(got) != 5 {
		t.Errorf("--mode orchestrator returned %d tools (%v), want 5", len(got), got)
	}

	drvCS := connectStdioSubprocess(t, binPath, "--mode", "driver")
	if got := toolNames(t, drvCS); len(got) != 4 {
		t.Errorf("--mode driver returned %d tools (%v), want 4", len(got), got)
	}
}

func TestStdioSubprocess_FullLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary stdio E2E test in -short mode")
	}

	binPath := buildRiptideTestBinary(t)
	sessionsDir := t.TempDir()

	// Seed one recorded session on disk for Mode A inspection over real stdio.
	sessDir := filepath.Join(sessionsDir, "stdio-sess-01")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	sampleLog := strings.Join([]string{
		"2026/12/21 11:40:00 [log] Prompt: Stdio E2E smoke <nil>",
		"2026/12/21 11:40:01 [status] Turn 1/5: Sending request... <nil>",
		"2026/12/21 11:40:02 [webmcp] Injected WebMCP manifest (5 tool(s), rev=0) <nil>",
		"2026/12/21 11:40:03 [status] Session Finished. <nil>",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "session.log"), []byte(sampleLog), 0644); err != nil {
		t.Fatalf("WriteFile(session.log) failed: %v", err)
	}

	ts := httptest.NewServer(testfixtures.WebMCPHandler())
	defer ts.Close()

	cs := connectStdioSubprocess(t, binPath, "--sessions-dir", sessionsDir)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Verify all 9 tools over real stdio transport.
	if got := toolNames(t, cs); len(got) != 9 {
		t.Fatalf("full stdio mode returned %d tools (%v), want 9", len(got), got)
	}

	// 2. Mode A: sessions list reads custom --sessions-dir over stdio.
	sessRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "riptide_sessions_list",
		Arguments: map[string]any{"webmcp_only": true},
	})
	if err != nil || sessRes.IsError {
		t.Fatalf("riptide_sessions_list over stdio failed: err=%v isError=%v", err, sessRes != nil && sessRes.IsError)
	}
	var listOut sessionsListOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, sessRes)), &listOut); err != nil {
		t.Fatalf("Unmarshal(listOut) failed: %v", err)
	}
	if len(listOut.Sessions) != 1 || listOut.Sessions[0].ID != "stdio-sess-01" {
		t.Fatalf("listOut.Sessions = %+v, want [stdio-sess-01]", listOut.Sessions)
	}

	// 3. Mode A: WebMCP call with PNG ImageContent over real 32 MiB stdio pipe.
	callRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "riptide_webmcp_call",
		Arguments: map[string]any{
			"url":       ts.URL,
			"tool_name": "add_badge",
			"args":      map[string]any{"label": "Stdio Badge"},
		},
	})
	if err != nil || callRes.IsError {
		t.Fatalf("riptide_webmcp_call over stdio failed: err=%v text=%q", err, extractJSONText(t, callRes))
	}
	if !bytes.HasPrefix(extractPNG(callRes), []byte("\x89PNG")) {
		t.Fatal("riptide_webmcp_call over stdio did not return valid PNG ImageContent")
	}

	// 4. Mode B: stateful browser_open -> browser_act -> browser_close over real stdio.
	openRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_open",
		Arguments: map[string]any{
			"url":    ts.URL,
			"width":  800,
			"height": 600,
		},
	})
	if err != nil || openRes.IsError {
		t.Fatalf("browser_open over stdio failed: err=%v", err)
	}
	var openSnap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, openRes)), &openSnap); err != nil {
		t.Fatalf("Unmarshal(openSnap) failed: %v", err)
	}

	actRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           openSnap.HandleID,
			"action":              "webmcp_execute_tool",
			"expected_capture_id": openSnap.CaptureID,
			"args": map[string]any{
				"name": "describe_board",
				"args": map[string]any{},
			},
		},
	})
	if err != nil || actRes.IsError {
		t.Fatalf("browser_act over stdio failed: err=%v text=%q", err, extractJSONText(t, actRes))
	}
	if !bytes.HasPrefix(extractPNG(actRes), []byte("\x89PNG")) {
		t.Fatal("browser_act over stdio did not return PNG ImageContent")
	}

	closeRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": openSnap.HandleID},
	})
	if err != nil || closeRes.IsError {
		t.Fatalf("browser_close over stdio failed: err=%v", err)
	}
}

func TestStdioSubprocess_LiveWebMCP(t *testing.T) {
	if os.Getenv("RIPTIDE_LIVE_WEBMCP") != "1" {
		t.Skip("set RIPTIDE_LIVE_WEBMCP=1 to run live stdio MCP test against https://webmcp-live.ghc.wtf/")
	}

	binPath := buildRiptideTestBinary(t)
	cs := connectStdioSubprocess(t, binPath)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Discover all 17 live studio tools via Mode A over real stdio.
	listRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "riptide_webmcp_list",
		Arguments: map[string]any{"url": "https://webmcp-live.ghc.wtf/"},
	})
	if err != nil || listRes.IsError {
		t.Fatalf("live riptide_webmcp_list failed: err=%v text=%q", err, extractJSONText(t, listRes))
	}
	var listOut webMCPListOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, listRes)), &listOut); err != nil {
		t.Fatalf("Unmarshal(live listOut) failed: %v", err)
	}
	if listOut.Diagnostics == nil || !listOut.Diagnostics.Available {
		t.Fatalf("expected live WebMCP available=true, got %+v", listOut.Diagnostics)
	}
	if len(listOut.Tools) < 17 {
		t.Fatalf("expected >= 17 live studio WebMCP tools, got %d", len(listOut.Tools))
	}

	// 2. Open Mode B stateful handle, call read-only describe_board, verify PNG + close.
	openRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_open",
		Arguments: map[string]any{"url": "https://webmcp-live.ghc.wtf/"},
	})
	if err != nil || openRes.IsError {
		t.Fatalf("live browser_open failed: err=%v", err)
	}
	var openSnap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, openRes)), &openSnap); err != nil {
		t.Fatalf("Unmarshal(live openSnap) failed: %v", err)
	}
	if len(openSnap.WebMCPTools) < 17 {
		t.Fatalf("live browser_open discovered %d WebMCP tools, want >= 17", len(openSnap.WebMCPTools))
	}

	actRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           openSnap.HandleID,
			"action":              "webmcp_execute_tool",
			"expected_capture_id": openSnap.CaptureID,
			"args": map[string]any{
				"name": "describe_board",
				"args": map[string]any{},
			},
		},
	})
	if err != nil || actRes.IsError {
		t.Fatalf("live browser_act(describe_board) failed: err=%v text=%q", err, extractJSONText(t, actRes))
	}
	if !bytes.HasPrefix(extractPNG(actRes), []byte("\x89PNG")) {
		t.Fatal("live browser_act did not return PNG ImageContent")
	}

	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": openSnap.HandleID},
	}); err != nil {
		t.Fatalf("live browser_close failed: %v", err)
	}
}
