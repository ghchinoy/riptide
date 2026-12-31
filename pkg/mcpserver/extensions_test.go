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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

func TestRiptideRun_DesktopDriverOptions(t *testing.T) {
	sessionsDir := t.TempDir()
	srv, cs := connectInMemory(t, Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   sessionsDir,
		GoogleProject: "test-proj",
		DefaultModel:  "gemini-helium",
	})

	var capturedOpts computer.RunOptions
	srv.newGenAIClient = func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
		return nil, nil
	}
	srv.runSession = func(_ context.Context, _ *genai.Client, dir, sid, prompt string, _ computer.Observer, _ computer.SafetyHandler, opts computer.RunOptions) error {
		capturedOpts = opts
		logLine := "2026/12/31 14:00:00 [log] Prompt: " + prompt + "\n2026/12/31 14:00:01 [status] Goal Achieved.\n2026/12/31 14:00:01 [status] Session Finished.\n"
		return os.WriteFile(filepath.Join(dir, sid, "session.log"), []byte(logLine), 0o644)
	}

	featurePath := filepath.Join(t.TempDir(), "calc.feature")
	featureBody := `Feature: Calculator
  @calculator
  Scenario: Multiply numbers
    Given Calculator is open
    When I compute 6 * 7
    Then the display shows 42
`
	if err := os.WriteFile(featurePath, []byte(featureBody), 0o644); err != nil {
		t.Fatalf("write feature: %v", err)
	}

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_run",
		Arguments: map[string]any{
			"feature":    featurePath,
			"driver":     "macos",
			"driver_cmd": "/usr/local/bin/riptide-macos-driver mcp",
			"target_app": "com.apple.calculator",
			"video":      true,
		},
	})
	if err != nil {
		t.Fatalf("CallTool(riptide_run) failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("riptide_run returned tool error: %+v", res.Content)
	}

	if capturedOpts.DriverKind != computer.DriverMacOS {
		t.Errorf("DriverKind = %q, want %q", capturedOpts.DriverKind, computer.DriverMacOS)
	}
	if capturedOpts.DriverCommand != "/usr/local/bin/riptide-macos-driver mcp" {
		t.Errorf("DriverCommand = %q", capturedOpts.DriverCommand)
	}
	if capturedOpts.TargetApp != "com.apple.calculator" {
		t.Errorf("TargetApp = %q", capturedOpts.TargetApp)
	}
	if !capturedOpts.MakeVideo {
		t.Errorf("MakeVideo = false, want true")
	}
	if capturedOpts.Invariants != nil {
		t.Errorf("expected Layer 1 Chrome invariants to be nil for macos desktop driver, got %+v", capturedOpts.Invariants)
	}

	// Invalid driver should return an error.
	badRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_run",
		Arguments: map[string]any{
			"prompt": "test invalid driver",
			"driver": "bogus-driver",
		},
	})
	if err == nil && !badRes.IsError {
		t.Fatalf("expected error for invalid driver")
	}
}

func TestRiptideTest_DryRunAndExecuteFormats(t *testing.T) {
	sessionsDir := t.TempDir()
	srv, cs := connectInMemory(t, Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   sessionsDir,
		GoogleProject: "test-proj",
		DefaultModel:  "gemini-helium",
	})

	suiteDir := t.TempDir()
	featurePath := filepath.Join(suiteDir, "demo.feature")
	featureBody := `Feature: Desktop & Web Demo
  @smoke
  Scenario: Quick check
    Given the app is ready
    When I click the button
    Then the status reads ok

  @slow
  Scenario: Slow check
    Given the app is ready
    When I wait
    Then nothing fails
`
	if err := os.WriteFile(featurePath, []byte(featureBody), 0o644); err != nil {
		t.Fatalf("write feature: %v", err)
	}
	suiteJSON := `{
  "name": "mcp-suite-demo",
  "description": "Demo suite for MCP riptide_test",
  "driver": "macos",
  "target_app": "com.apple.calculator",
  "models": ["gemini-helium"],
  "thinking_levels": ["LOW"],
  "scenarios": [
    {
      "id": "smoke_case",
      "name": "Smoke Check",
      "feature": "demo.feature",
      "tags": "@smoke",
      "assertions": {
        "expected_outcomes": ["goal_achieved"]
      }
    }
  ]
}`
	manifestPath := filepath.Join(suiteDir, "suite.json")
	if err := os.WriteFile(manifestPath, []byte(suiteJSON), 0o644); err != nil {
		t.Fatalf("write suite.json: %v", err)
	}

	// 1. Dry-run expands matrix without calling Vertex AI.
	dryRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_test",
		Arguments: map[string]any{
			"target":  manifestPath,
			"dry_run": true,
		},
	})
	if err != nil || dryRes.IsError {
		t.Fatalf("riptide_test dry_run failed: err=%v res=%+v", err, dryRes)
	}
	var dryOut riptideTestOutput
	if err := json.Unmarshal([]byte(dryRes.Content[0].(*mcp.TextContent).Text), &dryOut); err != nil {
		t.Fatalf("decode dry_run output: %v", err)
	}
	if !dryOut.DryRun || len(dryOut.PlannedCases) != 1 || dryOut.PlannedCases[0].Scenario.ID != "smoke_case" {
		t.Fatalf("unexpected dry_run output: %+v", dryOut)
	}

	// 2. Execute with stubbed runSession and format="all" (JSON + Markdown + JUnit).
	var sawOpts computer.RunOptions
	srv.newGenAIClient = func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
		return nil, nil
	}
	srv.runSession = func(_ context.Context, _ *genai.Client, dir, sid, prompt string, _ computer.Observer, _ computer.SafetyHandler, opts computer.RunOptions) error {
		sawOpts = opts
		sPath := filepath.Join(dir, sid)
		logBody := strings.Join([]string{
			"2026/12/31 14:00:00 [log] Prompt: " + prompt,
			"2026/12/31 14:00:01 [status] Turn 1/10: Sending request...",
			"2026/12/31 14:00:02 [log] Model response received in 1.2s",
			"2026/12/31 14:00:02 [action] Tool Call: click map[x:100 y:200]",
			"2026/12/31 14:00:03 [status] Goal Achieved.",
			"2026/12/31 14:00:03 [status] Session Finished.",
		}, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(sPath, "session.log"), []byte(logBody), 0o644); err != nil {
			return err
		}
		ver := computer.SessionVerification{
			Passed: true,
			Verification: &computer.VerificationReport{
				Passed: true,
				Steps: []computer.StepVerdict{{
					Step:     "Then the status reads ok",
					Status:   computer.StepVerdictPass,
					Evidence: "Observed ok banner",
				}},
			},
		}
		rawVer, _ := json.Marshal(ver)
		return os.WriteFile(filepath.Join(sPath, "verification.json"), rawVer, 0o644)
	}

	execRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_test",
		Arguments: map[string]any{
			"target": manifestPath,
			"format": "all",
		},
	})
	if err != nil || execRes.IsError {
		t.Fatalf("riptide_test execute failed: err=%v res=%+v", err, execRes)
	}
	var execOut riptideTestOutput
	if err := json.Unmarshal([]byte(execRes.Content[0].(*mcp.TextContent).Text), &execOut); err != nil {
		t.Fatalf("decode execute output: %v", err)
	}
	if sawOpts.DriverKind != computer.DriverMacOS || sawOpts.TargetApp != "com.apple.calculator" {
		t.Errorf("unexpected driver opts: kind=%q target=%q", sawOpts.DriverKind, sawOpts.TargetApp)
	}
	if execOut.Report == nil || execOut.Report.Total != 1 || execOut.Report.Passed != 1 || execOut.Report.Failed != 0 {
		t.Fatalf("unexpected suite report: %+v", execOut.Report)
	}
	if !strings.Contains(execOut.Markdown, "# Riptide Suite Report: `mcp-suite-demo`") {
		t.Errorf("expected markdown report header, got %q", execOut.Markdown)
	}
	if !strings.Contains(execOut.JUnitXML, "<testsuites") {
		t.Errorf("expected junit xml output, got %q", execOut.JUnitXML)
	}
}

func TestSessionResources_ReadAndTraversalGuard(t *testing.T) {
	sessionsDir := t.TempDir()
	sessID := "sess-res-001"
	sessPath := filepath.Join(sessionsDir, sessID)
	shotsPath := filepath.Join(sessPath, "screenshots")
	if err := os.MkdirAll(shotsPath, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	verJSON := `{"outcome":{"passed":true,"verdicts":[{"step":"Then ok","status":"pass"}]}}`
	logText := "2026/12/31 14:00:00 [status] Goal Achieved.\n"
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x01}

	if err := os.WriteFile(filepath.Join(sessPath, "verification.json"), []byte(verJSON), 0o644); err != nil {
		t.Fatalf("write verification.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessPath, "session.log"), []byte(logText), 0o644); err != nil {
		t.Fatalf("write session.log: %v", err)
	}
	if err := os.WriteFile(filepath.Join(shotsPath, "turn_2_post.png"), pngBytes, 0o644); err != nil {
		t.Fatalf("write screenshot: %v", err)
	}
	// Canary file outside sessionsDir to prove traversal cannot escape.
	outsideFile := filepath.Join(filepath.Dir(sessionsDir), "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o644)

	_, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: sessionsDir,
	})

	ctx := context.Background()

	// 1. Resource templates listed.
	tmplRes, err := cs.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatalf("ListResourceTemplates: %v", err)
	}
	wantTemplates := map[string]bool{
		uriTemplateSessionVerification: false,
		uriTemplateSessionLog:          false,
		uriTemplateSessionScreenshot:   false,
	}
	for _, tmpl := range tmplRes.ResourceTemplates {
		if _, ok := wantTemplates[tmpl.URITemplate]; ok {
			wantTemplates[tmpl.URITemplate] = true
		}
	}
	for u, seen := range wantTemplates {
		if !seen {
			t.Errorf("resource template %q not advertised", u)
		}
	}

	// 2. Read verification.json
	vRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "riptide://sessions/" + sessID + "/verification"})
	if err != nil {
		t.Fatalf("ReadResource(verification): %v", err)
	}
	if len(vRes.Contents) != 1 || vRes.Contents[0].MIMEType != "application/json" || vRes.Contents[0].Text != verJSON {
		t.Errorf("unexpected verification resource: %+v", vRes.Contents)
	}

	// 3. Read session.log
	lRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "riptide://sessions/" + sessID + "/log"})
	if err != nil {
		t.Fatalf("ReadResource(log): %v", err)
	}
	if len(lRes.Contents) != 1 || lRes.Contents[0].MIMEType != "text/plain" || lRes.Contents[0].Text != logText {
		t.Errorf("unexpected log resource: %+v", lRes.Contents)
	}

	// 4. Read screenshot PNG blob
	sRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "riptide://sessions/" + sessID + "/screenshots/2"})
	if err != nil {
		t.Fatalf("ReadResource(screenshot): %v", err)
	}
	if len(sRes.Contents) != 1 || sRes.Contents[0].MIMEType != "image/png" || !bytes.Equal(sRes.Contents[0].Blob, pngBytes) {
		t.Errorf("unexpected screenshot resource: %+v", sRes.Contents)
	}

	// 5. Missing artifact returns error.
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "riptide://sessions/" + sessID + "/screenshots/99"}); err == nil {
		t.Errorf("expected error for missing screenshot turn")
	}

	// 6. Path traversal and malformed turns rejected.
	badURIs := []string{
		"riptide://sessions/../secret/log",
		"riptide://sessions/%2e%2e/log",
		"riptide://sessions/foo%2fbar/log",
		"riptide://sessions/" + sessID + "/screenshots/..%2f..%2fsecret",
		"riptide://sessions/" + sessID + "/screenshots/abc",
	}
	for _, bad := range badURIs {
		if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: bad}); err == nil {
			t.Errorf("expected traversal/invalid URI %q to be rejected", bad)
		}
	}
}

func TestPrompts_ListAndGet(t *testing.T) {
	_, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
	})
	ctx := context.Background()

	listRes, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("ListPrompts: %v", err)
	}
	want := map[string]bool{
		"audit-page":     false,
		"inspect-webmcp": false,
		"run-gherkin":    false,
	}
	for _, p := range listRes.Prompts {
		if _, ok := want[p.Name]; ok {
			want[p.Name] = true
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("prompt %q not listed", name)
		}
	}

	// audit-page
	auditRes, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "audit-page",
		Arguments: map[string]string{"url": "https://example.com", "focus": "contrast"},
	})
	if err != nil {
		t.Fatalf("GetPrompt(audit-page): %v", err)
	}
	if len(auditRes.Messages) != 1 || !strings.Contains(auditRes.Messages[0].Content.(*mcp.TextContent).Text, "contrast") {
		t.Errorf("unexpected audit-page prompt: %+v", auditRes.Messages)
	}

	// inspect-webmcp
	wmRes, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "inspect-webmcp",
		Arguments: map[string]string{"url": "https://webmcp-live.ghc.wtf"},
	})
	if err != nil {
		t.Fatalf("GetPrompt(inspect-webmcp): %v", err)
	}
	if len(wmRes.Messages) != 1 || !strings.Contains(wmRes.Messages[0].Content.(*mcp.TextContent).Text, "riptide_webmcp_list") {
		t.Errorf("unexpected inspect-webmcp prompt: %+v", wmRes.Messages)
	}
	// Conflicting url + attach_url rejected.
	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "inspect-webmcp",
		Arguments: map[string]string{"url": "https://example.com", "attach_url": "http://localhost:9222"},
	}); err == nil {
		t.Errorf("expected error when both url and attach_url are provided")
	}

	// run-gherkin
	ghRes, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "run-gherkin",
		Arguments: map[string]string{"feature": "/abs/suite.feature", "tags": "@smoke"},
	})
	if err != nil {
		t.Fatalf("GetPrompt(run-gherkin): %v", err)
	}
	if len(ghRes.Messages) != 1 || !strings.Contains(ghRes.Messages[0].Content.(*mcp.TextContent).Text, "@smoke") {
		t.Errorf("unexpected run-gherkin prompt: %+v", ghRes.Messages)
	}
}

func TestSEP2640_ProgressiveDisclosureReferencesReadable(t *testing.T) {
	_, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
	})
	ctx := context.Background()

	refURIs := []struct {
		uri     string
		snippet string
	}{
		{"skill://riptide-browser-driver/references/actions.md", "select_option"},
		{"skill://riptide-gherkin-bdd/references/invariants.md", "no_uncaught_exceptions"},
		{"skill://riptide-webmcp/references/diagnostics.md", "consequentialHint"},
	}
	for _, tc := range refURIs {
		res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: tc.uri})
		if err != nil {
			t.Fatalf("ReadResource(%q) failed: %v", tc.uri, err)
		}
		if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, tc.snippet) {
			t.Errorf("ReadResource(%q) missing snippet %q", tc.uri, tc.snippet)
		}
	}
}
