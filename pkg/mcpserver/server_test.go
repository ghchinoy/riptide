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
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/riptide/internal/testfixtures"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func connectInMemory(t *testing.T, cfg Config) (*Server, *mcp.ClientSession) {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%+v) failed: %v", cfg, err)
	}
	t.Cleanup(srv.Close)

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()

	serverDone := make(chan struct{})
	go func() {
		_ = srv.MCPServer().Run(ctx, st)
		close(serverDone)
	}()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		<-serverDone
	})
	return srv, cs
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func extractJSONText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			return tc.Text
		}
	}
	t.Fatalf("CallToolResult contained no TextContent: %+v", res.Content)
	return ""
}

func extractPNG(res *mcp.CallToolResult) []byte {
	for _, c := range res.Content {
		if ic, ok := c.(*mcp.ImageContent); ok && ic.MIMEType == "image/png" {
			return ic.Data
		}
	}
	return nil
}

func TestNew_ToolDiscoveryModes(t *testing.T) {
	if _, err := New(Config{Mode: "invalid"}); err == nil {
		t.Fatal("New(invalid mode) = nil, want error")
	}

	_, orchCS := connectInMemory(t, Config{Mode: ModeOrchestrator, SessionsDir: t.TempDir()})
	gotOrch := toolNames(t, orchCS)
	wantOrch := []string{
		"riptide_run",
		"riptide_session_get",
		"riptide_sessions_list",
		"riptide_test",
		"riptide_webmcp_call",
		"riptide_webmcp_list",
	}
	if strings.Join(gotOrch, ",") != strings.Join(wantOrch, ",") {
		t.Errorf("orchestrator tools = %v, want %v", gotOrch, wantOrch)
	}

	_, drvCS := connectInMemory(t, Config{Mode: ModeDriver, SessionsDir: t.TempDir()})
	gotDrv := toolNames(t, drvCS)
	wantDrv := []string{
		"browser_act",
		"browser_close",
		"browser_observe",
		"browser_open",
	}
	if strings.Join(gotDrv, ",") != strings.Join(wantDrv, ",") {
		t.Errorf("driver tools = %v, want %v", gotDrv, wantDrv)
	}

	_, fullCS := connectInMemory(t, Config{Mode: ModeFull, SessionsDir: t.TempDir()})
	gotFull := toolNames(t, fullCS)
	if len(gotFull) != len(wantOrch)+len(wantDrv) {
		t.Errorf("full mode tools (%d) = %v, want %d tools", len(gotFull), gotFull, len(wantOrch)+len(wantDrv))
	}
}

func TestModeA_SessionsListAndGet(t *testing.T) {
	sessionsDir := t.TempDir()
	sessDir := filepath.Join(sessionsDir, "sess-mcp-01")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	logBody := strings.Join([]string{
		"2026/12/21 11:00:00 [log] Prompt: Verify MCP session lookup <nil>",
		"2026/12/21 11:00:01 [status] Turn 1/5: Sending request... <nil>",
		"2026/12/21 11:00:02 [webmcp] Injected WebMCP manifest (5 tool(s), rev=0) <nil>",
		"2026/12/21 11:00:03 [action] Tool Call: webmcp_execute_tool <nil>",
		"2026/12/21 11:00:04 [status] Session Finished. <nil>",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "session.log"), []byte(logBody), 0644); err != nil {
		t.Fatalf("WriteFile(session.log) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.mp4"), []byte("ftyp"), 0644); err != nil {
		t.Fatalf("WriteFile(session.mp4) failed: %v", err)
	}
	verJSON := `{"passed":true,"invariants":{"passed":true,"checks_run":12}}`
	if err := os.WriteFile(filepath.Join(sessDir, "verification.json"), []byte(verJSON), 0644); err != nil {
		t.Fatalf("WriteFile(verification.json) failed: %v", err)
	}

	_, cs := connectInMemory(t, Config{Mode: ModeOrchestrator, SessionsDir: sessionsDir})

	listRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_sessions_list",
		Arguments: map[string]any{"webmcp_only": true},
	})
	if err != nil {
		t.Fatalf("CallTool(riptide_sessions_list) failed: %v", err)
	}
	if listRes.IsError {
		t.Fatalf("riptide_sessions_list returned IsError: %s", extractJSONText(t, listRes))
	}

	var listOut sessionsListOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, listRes)), &listOut); err != nil {
		t.Fatalf("Unmarshal(listOut) failed: %v", err)
	}
	if len(listOut.Sessions) != 1 || listOut.Sessions[0].ID != "sess-mcp-01" || !listOut.Sessions[0].HasVideo {
		t.Fatalf("listOut.Sessions = %+v, want 1 session sess-mcp-01 with HasVideo=true", listOut.Sessions)
	}

	getRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_session_get",
		Arguments: map[string]any{"session_id": "sess-mcp-01", "include_logs": true},
	})
	if err != nil {
		t.Fatalf("CallTool(riptide_session_get) failed: %v", err)
	}
	if getRes.IsError {
		t.Fatalf("riptide_session_get returned IsError: %s", extractJSONText(t, getRes))
	}
	var getOut sessionGetOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, getRes)), &getOut); err != nil {
		t.Fatalf("Unmarshal(getOut) failed: %v", err)
	}
	if getOut.Session.TurnCount != 1 || getOut.Verification == nil || !getOut.Verification.Passed || getOut.Verification.Invariants.ChecksRun != 12 {
		t.Errorf("getOut = %+v, want 1 turn and passing verification with 12 checks", getOut)
	}
}

func TestModeA_WebMCPListAndCall_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome MCP integration test in -short mode")
	}

	ts := httptest.NewServer(testfixtures.WebMCPHandler())
	defer ts.Close()

	_, cs := connectInMemory(t, Config{Mode: ModeOrchestrator, SessionsDir: t.TempDir()})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 1. Discover WebMCP tools via Mode A.
	listRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "riptide_webmcp_list",
		Arguments: map[string]any{"url": ts.URL},
	})
	if err != nil {
		t.Fatalf("riptide_webmcp_list failed: %v", err)
	}
	if listRes.IsError {
		t.Fatalf("riptide_webmcp_list IsError: %s", extractJSONText(t, listRes))
	}
	var listOut webMCPListOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, listRes)), &listOut); err != nil {
		t.Fatalf("Unmarshal(webMCPListOutput) failed: %v", err)
	}
	if listOut.Diagnostics == nil || !listOut.Diagnostics.Available {
		t.Fatalf("expected WebMCP available=true, got %+v", listOut.Diagnostics)
	}
	if len(listOut.Tools) < 4 {
		t.Fatalf("expected >=4 visible WebMCP tools, got %d", len(listOut.Tools))
	}

	// 2. Call read-only tool and verify PNG ImageContent is returned.
	callRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "riptide_webmcp_call",
		Arguments: map[string]any{
			"url":       ts.URL,
			"tool_name": "add_badge",
			"args":      map[string]any{"label": "MCP Badge"},
		},
	})
	if err != nil {
		t.Fatalf("riptide_webmcp_call(add_badge) failed: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("riptide_webmcp_call(add_badge) IsError: %s", extractJSONText(t, callRes))
	}
	png := extractPNG(callRes)
	if !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatalf("expected valid PNG ImageContent from riptide_webmcp_call, got %d bytes", len(png))
	}

	// 3. Consequential tool must FAIL CLOSED when allow_consequential is omitted.
	blockedRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "riptide_webmcp_call",
		Arguments: map[string]any{
			"url":       ts.URL,
			"tool_name": "clear_board",
		},
	})
	if err != nil {
		t.Fatalf("riptide_webmcp_call(clear_board blocked) RPC error: %v", err)
	}
	if !blockedRes.IsError {
		t.Fatalf("expected clear_board without allow_consequential to fail closed (IsError=true)")
	}

	// 4. Consequential tool succeeds when allow_consequential=true.
	allowedRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "riptide_webmcp_call",
		Arguments: map[string]any{
			"url":                 ts.URL,
			"tool_name":           "clear_board",
			"allow_consequential": true,
			"include_screenshot":  false,
		},
	})
	if err != nil {
		t.Fatalf("riptide_webmcp_call(clear_board allowed) failed: %v", err)
	}
	if allowedRes.IsError {
		t.Fatalf("expected clear_board with allow_consequential=true to succeed: %s", extractJSONText(t, allowedRes))
	}
}

func TestModeB_BrowserDriverLifecycle_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome Mode B driver integration test in -short mode")
	}

	ts := httptest.NewServer(testfixtures.WebMCPHandler())
	defer ts.Close()

	t.Setenv("TEST_MCP_SECRET", "super-secret-value-999")
	_, cs := connectInMemory(t, Config{Mode: ModeDriver, SessionsDir: t.TempDir()})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 1. Open stateful browser handle with secret env ref.
	openRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_open",
		Arguments: map[string]any{
			"url":         ts.URL,
			"width":       800,
			"height":      600,
			"secret_envs": []string{"API_KEY=TEST_MCP_SECRET"},
		},
	})
	if err != nil {
		t.Fatalf("browser_open failed: %v", err)
	}
	if openRes.IsError {
		t.Fatalf("browser_open IsError: %s", extractJSONText(t, openRes))
	}
	var openSnap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, openRes)), &openSnap); err != nil {
		t.Fatalf("Unmarshal(openSnap) failed: %v", err)
	}
	if openSnap.HandleID == "" || openSnap.CaptureID != "cap-1" || len(openSnap.WebMCPTools) < 4 {
		t.Fatalf("unexpected openSnap: %+v", openSnap)
	}
	if !bytes.HasPrefix(extractPNG(openRes), []byte("\x89PNG")) {
		t.Fatal("browser_open did not return PNG ImageContent")
	}

	// 2. Observe with AXTree enabled (advances capture_id to cap-2).
	obsRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_observe",
		Arguments: map[string]any{
			"handle_id":   openSnap.HandleID,
			"include_axt": true,
		},
	})
	if err != nil || obsRes.IsError {
		t.Fatalf("browser_observe failed: err=%v isError=%v", err, obsRes != nil && obsRes.IsError)
	}
	var obsSnap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, obsRes)), &obsSnap); err != nil {
		t.Fatalf("Unmarshal(obsSnap) failed: %v", err)
	}
	if obsSnap.CaptureID != "cap-2" || len(obsSnap.AXTree) == 0 {
		t.Fatalf("expected cap-2 and non-empty AXTree, got capture=%q ax=%d", obsSnap.CaptureID, len(obsSnap.AXTree))
	}
	// Default on_change mode must omit full schemas on unchanged turns and emit compact names instead.
	if len(obsSnap.WebMCPTools) != 0 || len(obsSnap.WebMCPToolNames) < 4 || obsSnap.WebMCPToolsChanged {
		t.Fatalf("expected compact unchanged WebMCP snapshot on observe, got tools=%d names=%d changed=%v",
			len(obsSnap.WebMCPTools), len(obsSnap.WebMCPToolNames), obsSnap.WebMCPToolsChanged)
	}

	// Explicit webmcp_tools_mode=full must return full schemas on demand.
	fullObsRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_observe",
		Arguments: map[string]any{
			"handle_id":          openSnap.HandleID,
			"include_screenshot": false,
			"webmcp_tools_mode":  "full",
		},
	})
	if err != nil || fullObsRes.IsError {
		t.Fatalf("browser_observe(full) failed: err=%v", err)
	}
	var fullObsSnap browserSnapshot
	if err := json.Unmarshal([]byte(extractJSONText(t, fullObsRes)), &fullObsSnap); err != nil {
		t.Fatalf("Unmarshal(fullObsSnap) failed: %v", err)
	}
	if fullObsSnap.CaptureID != "cap-3" || len(fullObsSnap.WebMCPTools) < 4 || extractPNG(fullObsRes) != nil {
		t.Fatalf("expected cap-3, >=4 full tools, and no PNG; got cap=%q tools=%d png=%d",
			fullObsSnap.CaptureID, len(fullObsSnap.WebMCPTools), len(extractPNG(fullObsRes)))
	}

	// 3. Stale expected_capture_id must be rejected cleanly.
	staleRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           openSnap.HandleID,
			"action":              "wait",
			"args":                map[string]any{"seconds": 0},
			"expected_capture_id": "cap-1",
		},
	})
	if err != nil {
		t.Fatalf("browser_act(stale) RPC error: %v", err)
	}
	if !staleRes.IsError || !strings.Contains(extractJSONText(t, staleRes), "stale capture_id") {
		t.Fatalf("expected stale capture_id error, got isError=%v text=%q", staleRes.IsError, extractJSONText(t, staleRes))
	}

	// 3b. Consequential WebMCP call without allow_consequential must fail closed with an actionable hint.
	deniedRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           openSnap.HandleID,
			"action":              "webmcp_execute_tool",
			"expected_capture_id": "cap-3",
			"args": map[string]any{
				"name": "clear_board",
				"args": map[string]any{},
			},
		},
	})
	if err != nil {
		t.Fatalf("browser_act(clear_board denied) RPC error: %v", err)
	}
	deniedText := extractJSONText(t, deniedRes)
	if !deniedRes.IsError || !strings.Contains(deniedText, "allow_consequential=true") {
		t.Fatalf("expected consequential denial with allow_consequential=true hint, got isError=%v text=%q", deniedRes.IsError, deniedText)
	}

	// 4. Act via webmcp_execute_tool with valid expected_capture_id and secret substitution + redaction.
	actRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "browser_act",
		Arguments: map[string]any{
			"handle_id":           openSnap.HandleID,
			"action":              "webmcp_execute_tool",
			"expected_capture_id": "cap-3",
			"args": map[string]any{
				"name": "add_badge",
				"args": map[string]any{"label": "Token {{secret:API_KEY}}"},
			},
		},
	})
	if err != nil {
		t.Fatalf("browser_act(webmcp_execute_tool) failed: %v", err)
	}
	actText := extractJSONText(t, actRes)
	if actRes.IsError {
		t.Fatalf("browser_act(add_badge) IsError: %s", actText)
	}
	// Secret must be scrubbed from the returned MCP payload!
	if strings.Contains(actText, "super-secret-value-999") {
		t.Fatalf("raw secret leaked in browser_act response: %s", actText)
	}
	var actOut browserActOutput
	if err := json.Unmarshal([]byte(actText), &actOut); err != nil {
		t.Fatalf("Unmarshal(actOut) failed: %v", err)
	}
	if actOut.Snapshot.CaptureID != "cap-4" {
		t.Errorf("post-act capture_id = %q, want cap-4", actOut.Snapshot.CaptureID)
	}
	if len(actOut.Snapshot.WebMCPTools) != 0 || len(actOut.Snapshot.WebMCPToolNames) < 4 {
		t.Errorf("expected compact webmcp_tool_names on unchanged post-act snapshot, got tools=%d names=%d",
			len(actOut.Snapshot.WebMCPTools), len(actOut.Snapshot.WebMCPToolNames))
	}
	if !bytes.HasPrefix(extractPNG(actRes), []byte("\x89PNG")) {
		t.Fatal("browser_act did not return post-action PNG ImageContent")
	}

	// 5. Close handle and confirm subsequent observe fails cleanly.
	closeRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_close",
		Arguments: map[string]any{"handle_id": openSnap.HandleID},
	})
	if err != nil || closeRes.IsError {
		t.Fatalf("browser_close failed: err=%v", err)
	}
	afterClose, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "browser_observe",
		Arguments: map[string]any{"handle_id": openSnap.HandleID},
	})
	if err != nil {
		t.Fatalf("browser_observe after close RPC error: %v", err)
	}
	if !afterClose.IsError {
		t.Fatal("expected browser_observe on closed handle to return IsError=true")
	}
}

func TestParseWebMCPToolsMode(t *testing.T) {
	cases := []struct {
		in      string
		want    WebMCPToolsMode
		wantErr bool
	}{
		{"", WebMCPToolsOnChange, false},
		{"on_change", WebMCPToolsOnChange, false},
		{"FULL", WebMCPToolsFull, false},
		{" names ", WebMCPToolsNames, false},
		{"none", WebMCPToolsNone, false},
		{"compact", "", true},
	}
	for _, tc := range cases {
		got, err := parseWebMCPToolsMode(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseWebMCPToolsMode(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("parseWebMCPToolsMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPopulateWebMCPSnapshotLocked(t *testing.T) {
	toolsV1 := []computer.WebMCPTool{
		{Name: "describe_board", Description: "Describe board"},
		{Name: "add_badge", Description: "Add badge"},
	}
	toolsV2 := []computer.WebMCPTool{
		{Name: "describe_board", Description: "Describe board"},
		{Name: "add_badge", Description: "Add badge"},
		{Name: "clear_board", Description: "Clear board"},
	}

	h := &browserHandle{}

	// 1. First capture with on_change emits full schemas and marks changed.
	var snap1 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap1, toolsV1, 0, WebMCPToolsOnChange)
	if !snap1.WebMCPToolsChanged || len(snap1.WebMCPTools) != 2 || len(snap1.WebMCPToolNames) != 0 {
		t.Fatalf("snap1 = %+v, want changed=true, 2 full tools, 0 names", snap1)
	}

	// 2. Unchanged capture with on_change omits full schemas and returns compact names.
	var snap2 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap2, toolsV1, 0, WebMCPToolsOnChange)
	if snap2.WebMCPToolsChanged || len(snap2.WebMCPTools) != 0 || strings.Join(snap2.WebMCPToolNames, ",") != "describe_board,add_badge" {
		t.Fatalf("snap2 = %+v, want changed=false, 0 full tools, compact names", snap2)
	}

	// 3. Tool catalog update re-emits full schemas and marks changed.
	var snap3 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap3, toolsV2, 1, WebMCPToolsOnChange)
	if !snap3.WebMCPToolsChanged || snap3.WebMCPRevision != 1 || len(snap3.WebMCPTools) != 3 || len(snap3.WebMCPToolNames) != 0 {
		t.Fatalf("snap3 = %+v, want changed=true, rev=1, 3 full tools", snap3)
	}

	// 4. Explicit names mode emits only names.
	var snap4 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap4, toolsV2, 1, WebMCPToolsNames)
	if snap4.WebMCPToolsChanged || len(snap4.WebMCPTools) != 0 || len(snap4.WebMCPToolNames) != 3 {
		t.Fatalf("snap4 = %+v, want changed=false, 0 full tools, 3 names", snap4)
	}

	// 5. Explicit full mode emits full schemas even when unchanged.
	var snap5 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap5, toolsV2, 1, WebMCPToolsFull)
	if snap5.WebMCPToolsChanged || len(snap5.WebMCPTools) != 3 {
		t.Fatalf("snap5 = %+v, want changed=false, 3 full tools", snap5)
	}

	// 6. Navigating to a page without WebMCP marks changed=true and clears state.
	var snap6 browserSnapshot
	h.populateWebMCPSnapshotLocked(&snap6, nil, 0, WebMCPToolsOnChange)
	if !snap6.WebMCPToolsChanged || len(snap6.WebMCPTools) != 0 || len(snap6.WebMCPToolNames) != 0 {
		t.Fatalf("snap6 = %+v, want changed=true and empty tool lists", snap6)
	}
}
