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

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ghchinoy/riptide/pkg/computer"
)

func TestParseWebMCPArgsJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantKey string
		wantErr bool
	}{
		{name: "empty", input: "", wantErr: false},
		{name: "empty_object", input: "{}", wantErr: false},
		{name: "valid_object", input: `{"text":"hello"}`, wantKey: "text", wantErr: false},
		{name: "invalid_json", input: `{bad`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseWebMCPArgsJSON(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseWebMCPArgsJSON(%q) err = %v, wantErr=%v", tc.input, err, tc.wantErr)
			}
			if tc.wantKey != "" && got[tc.wantKey] == nil {
				t.Errorf("parseWebMCPArgsJSON(%q)[%q] = nil, want non-nil", tc.input, tc.wantKey)
			}
		})
	}
}

func TestFormatWebMCPAnnotationBadges(t *testing.T) {
	got := formatWebMCPAnnotationBadges(computer.WebMCPAnnotations{
		ReadOnlyHint:      true,
		ConsequentialHint: true,
	})
	if got != "readOnly,consequential" {
		t.Errorf("formatWebMCPAnnotationBadges(readOnly+consequential) = %q, want %q", got, "readOnly,consequential")
	}
	if empty := formatWebMCPAnnotationBadges(computer.WebMCPAnnotations{}); empty != "-" {
		t.Errorf("formatWebMCPAnnotationBadges(empty) = %q, want %q", empty, "-")
	}
}

func TestWebMCPCmd_OfflineInspectCallAndScreenshot(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body>
<h1>CLI WebMCP Fixture</h1>
<script>
const tools = [
	{
		name: "add_text",
		title: "Add Text",
		description: "Adds text to the page",
		inputSchema: { type: "object", properties: { text: { type: "string" } } },
		outputSchema: { type: "object", properties: { added: { type: "string" } } },
		annotations: { readOnlyHint: false }
	},
	{
		name: "clear_board",
		title: "Clear Board",
		description: "Destructive reset",
		annotations: { consequentialHint: true }
	}
];
const toolSet = new Set(tools);
Object.defineProperty(document, 'modelContext', {
	configurable: true,
	value: {
		getTools: () => tools.slice(),
		executeTool: async (toolObj, argsObj) => {
			if (!toolSet.has(toolObj)) {
				throw new TypeError("parameter 1 is not of type 'Tool'");
			}
			if (toolObj.name === 'add_text') {
				return { added: argsObj.text };
			}
			return { cleared: true };
		}
	}
});
</script>
</body></html>`)
	}))
	defer ts.Close()

	shotPath := filepath.Join(t.TempDir(), "shot.png")
	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	defer rootCmd.SetOut(nil)

	rootCmd.SetArgs([]string{
		"webmcp",
		"--url", ts.URL,
		"--call", "add_text",
		"--args", `{"text":"hello-cli"}`,
		"--screenshot", shotPath,
		"--json",
	})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("rootCmd.Execute(webmcp --url --call --screenshot --json) failed: %v", err)
	}

	var out webMCPCommandOutput
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("json.Unmarshal(webmcp --json) failed: %v\noutput:\n%s", err, buf.String())
	}
	if out.Diagnostics == nil || !out.Diagnostics.Available || len(out.Tools) != 2 {
		t.Fatalf("webmcp --json diagnostics/tools = (%+v, %d tools), want Available=true and 2 tools", out.Diagnostics, len(out.Tools))
	}
	if out.CallResult == nil || out.CallResult.ToolName != "add_text" {
		t.Fatalf("webmcp --json CallResult = %+v, want ToolName=add_text", out.CallResult)
	}
	if info, err := os.Stat(shotPath); err != nil || info.Size() == 0 {
		t.Errorf("screenshot %q stat = (%v, %v), want non-empty PNG", shotPath, info, err)
	}

	// Verify consequential tool fails closed in non-interactive --json mode without --allow-consequential.
	buf.Reset()
	rootCmd.SetArgs([]string{
		"webmcp",
		"--url", ts.URL,
		"--call", "clear_board",
		"--args", `{}`,
		"--screenshot", "",
		"--json",
	})
	if err := rootCmd.Execute(); err == nil {
		t.Error("rootCmd.Execute(webmcp --call clear_board without --allow-consequential) succeeded, want fail-closed error")
	}
}
