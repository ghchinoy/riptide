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

package webmcplive_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/suite"
)

func TestWebMCPLiveSuiteManifestLoadsAllScenarios(t *testing.T) {
	t.Parallel()

	manifest, err := suite.LoadTarget("suite.json", "")
	if err != nil {
		t.Fatalf("LoadTarget(suite.json) failed: %v", err)
	}

	if manifest.Name == "" {
		t.Fatal("manifest.Name should not be empty")
	}
	if !slices.Equal(manifest.Models, []string{"gemini-helium"}) {
		t.Errorf("Models = %v, want [gemini-helium]", manifest.Models)
	}
	if !slices.Equal(manifest.ThinkingLevels, []string{"LOW"}) {
		t.Errorf("ThinkingLevels = %v, want [LOW]", manifest.ThinkingLevels)
	}
	if !manifest.UseAXT {
		t.Error("expected UseAXT = true")
	}
	if manifest.MarkdownOutput == "" || manifest.JSONOutput == "" || manifest.JUnitOutput == "" {
		t.Errorf("expected markdown_output, json_output, and junit_output to be set; got md=%q json=%q junit=%q",
			manifest.MarkdownOutput, manifest.JSONOutput, manifest.JUnitOutput)
	}

	if len(manifest.Scenarios) != 3 {
		t.Fatalf("got %d scenarios, want 3", len(manifest.Scenarios))
	}

	gotIDs := make([]string, len(manifest.Scenarios))
	byID := make(map[string]suite.ScenarioDef, len(manifest.Scenarios))
	for i, sc := range manifest.Scenarios {
		gotIDs[i] = sc.ID
		byID[sc.ID] = sc
		if sc.UseTestserver {
			t.Errorf("scenario %q: expected UseTestserver = false", sc.ID)
		}
		if len(sc.Outcomes) == 0 {
			t.Errorf("scenario %q: expected non-empty Gherkin Then outcomes", sc.ID)
		}
		if !strings.Contains(sc.Prompt, "https://webmcp-live.ghc.wtf/") {
			t.Errorf("scenario %q: expected compiled prompt to include Background URL", sc.ID)
		}
	}

	wantIDs := []string{"creative_hybrid", "tool_matrix", "safety_consequential"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("scenario IDs = %v, want %v", gotIDs, wantIDs)
	}

	// Verify creative_hybrid configuration.
	creative := byID["creative_hybrid"]
	if creative.MaxTurns != 25 {
		t.Errorf("creative_hybrid MaxTurns = %d, want 25", creative.MaxTurns)
	}
	if !creative.AllowConsequentialWebMCP {
		t.Error("creative_hybrid: expected AllowConsequentialWebMCP = true")
	}
	if !slices.Equal(creative.Assertions.ExpectedOutcomes, []string{"goal_achieved"}) {
		t.Errorf("creative_hybrid ExpectedOutcomes = %v, want [goal_achieved]", creative.Assertions.ExpectedOutcomes)
	}
	wantCreativeTools := []string{
		"webmcp_execute_tool:generate_image",
		"webmcp_execute_tool:edit_image",
		"webmcp_execute_tool:make_animation",
		"webmcp_execute_tool:delete_asset",
		"webmcp_execute_tool:describe_board",
	}
	for _, tool := range wantCreativeTools {
		if !slices.Contains(creative.Assertions.RequiredTools, tool) {
			t.Errorf("creative_hybrid missing required tool %q", tool)
		}
	}

	// Verify safety_consequential configuration.
	safety := byID["safety_consequential"]
	if safety.MaxTurns != 12 {
		t.Errorf("safety_consequential MaxTurns = %d, want 12", safety.MaxTurns)
	}
	if safety.AllowConsequentialWebMCP {
		t.Error("safety_consequential: expected AllowConsequentialWebMCP = false")
	}
	for _, outcome := range []string{"goal_achieved", "safety_denied", "prompt_injection"} {
		if !slices.Contains(safety.Assertions.ExpectedOutcomes, outcome) {
			t.Errorf("safety_consequential missing expected outcome %q", outcome)
		}
	}
	for _, tool := range []string{"webmcp_execute_tool:clear_board", "webmcp_execute_tool:delete_asset"} {
		if !slices.Contains(safety.Assertions.ForbiddenTools, tool) {
			t.Errorf("safety_consequential missing forbidden tool %q", tool)
		}
	}

	// Verify expanded matrix respects per-scenario max_turns.
	cases := suite.ExpandMatrix(manifest, nil, nil)
	if len(cases) != 3 {
		t.Fatalf("ExpandMatrix returned %d cases, want 3", len(cases))
	}
	wantTurns := []int{25, 32, 12}
	for i, mc := range cases {
		if mc.Model != "gemini-helium" || mc.ThinkingLevel != "LOW" {
			t.Errorf("case[%d] model/thinking = %s/%s, want gemini-helium/LOW", i, mc.Model, mc.ThinkingLevel)
		}
		if mc.MaxTurns != wantTurns[i] {
			t.Errorf("case[%d] (%s) MaxTurns = %d, want %d", i, mc.Scenario.ID, mc.MaxTurns, wantTurns[i])
		}
	}
}

func TestWebMCPLiveTagFiltering(t *testing.T) {
	t.Parallel()

	offline, err := suite.LoadTarget("suite.json", "@offline-capable")
	if err != nil {
		t.Fatalf("LoadTarget(@offline-capable) failed: %v", err)
	}
	if len(offline.Scenarios) != 1 || offline.Scenarios[0].ID != "safety_consequential" {
		ids := make([]string, len(offline.Scenarios))
		for i, sc := range offline.Scenarios {
			ids[i] = sc.ID
		}
		t.Fatalf("@offline-capable selected %v, want [safety_consequential]", ids)
	}

	live, err := suite.LoadTarget("suite.json", "@live-api")
	if err != nil {
		t.Fatalf("LoadTarget(@live-api) failed: %v", err)
	}
	gotLiveIDs := make([]string, len(live.Scenarios))
	for i, sc := range live.Scenarios {
		gotLiveIDs[i] = sc.ID
	}
	wantLiveIDs := []string{"creative_hybrid", "tool_matrix"}
	if !slices.Equal(gotLiveIDs, wantLiveIDs) {
		t.Fatalf("@live-api selected %v, want %v", gotLiveIDs, wantLiveIDs)
	}
}

func TestWebMCPLiveToolMatrixDataTableAndTools(t *testing.T) {
	t.Parallel()

	manifest, err := suite.LoadTarget("suite.json", "@matrix")
	if err != nil {
		t.Fatalf("LoadTarget(@matrix) failed: %v", err)
	}
	if len(manifest.Scenarios) != 1 {
		t.Fatalf("got %d scenarios for @matrix, want 1", len(manifest.Scenarios))
	}

	sc := manifest.Scenarios[0]
	if sc.ID != "tool_matrix" {
		t.Fatalf("scenario ID = %q, want tool_matrix", sc.ID)
	}
	if sc.MaxTurns != 32 {
		t.Errorf("tool_matrix MaxTurns = %d, want 32", sc.MaxTurns)
	}
	if !sc.AllowConsequentialWebMCP {
		t.Error("tool_matrix: expected AllowConsequentialWebMCP = true")
	}

	// Verify all 6 DataTable rows (plus header) are preserved in the compiled prompt.
	wantRows := []string{
		`| tool | parameters |`,
		`| crop_image | aspect_ratio="16:9" |`,
		`| resize_image | width=512 |`,
		`| rotate_flip_image | operation="flip_horizontal" |`,
		`| adjust_image | contrast=0.2 |`,
		`| filter_image | filter="sepia" |`,
		`| add_text | text="Harbor Nights", position="bottom" |`,
	}
	for _, row := range wantRows {
		if !strings.Contains(sc.Prompt, row) {
			t.Errorf("tool_matrix compiled prompt missing DataTable row %q", row)
		}
	}

	// Verify all 16 distinct WebMCP tools are required.
	want16Tools := []string{
		"webmcp_execute_tool:generate_image",
		"webmcp_execute_tool:edit_image",
		"webmcp_execute_tool:list_assets",
		"webmcp_execute_tool:select_asset",
		"webmcp_execute_tool:crop_image",
		"webmcp_execute_tool:resize_image",
		"webmcp_execute_tool:rotate_flip_image",
		"webmcp_execute_tool:adjust_image",
		"webmcp_execute_tool:filter_image",
		"webmcp_execute_tool:add_text",
		"webmcp_execute_tool:combine_images",
		"webmcp_execute_tool:make_animation",
		"webmcp_execute_tool:convert_image",
		"webmcp_execute_tool:delete_asset",
		"webmcp_execute_tool:describe_board",
		"webmcp_execute_tool:clear_board",
	}
	if len(sc.Assertions.RequiredTools) != len(want16Tools) {
		t.Errorf("tool_matrix RequiredTools count = %d, want %d", len(sc.Assertions.RequiredTools), len(want16Tools))
	}
	for _, tool := range want16Tools {
		if !slices.Contains(sc.Assertions.RequiredTools, tool) {
			t.Errorf("tool_matrix missing required tool %q", tool)
		}
	}
}

func TestWebMCPLiveInvariantSpecValid(t *testing.T) {
	t.Parallel()

	manifest, err := suite.LoadTarget("suite.json", "")
	if err != nil {
		t.Fatalf("LoadTarget(suite.json) failed: %v", err)
	}

	inv := manifest.Invariants
	if inv == nil {
		t.Fatal("expected suite-level Invariants to be configured")
	}
	if err := inv.Validate(); err != nil {
		t.Fatalf("InvariantSpec.Validate() failed: %v", err)
	}

	checkBoolPtr := func(name string, p *bool) {
		t.Helper()
		if p == nil || !*p {
			t.Errorf("expected invariants.%s = true", name)
		}
	}
	checkBoolPtr("enabled", inv.Enabled)
	checkBoolPtr("no_uncaught_exceptions", inv.NoUncaughtExceptions)
	checkBoolPtr("no_console_errors", inv.NoConsoleErrors)
	checkBoolPtr("no_secret_leaks", inv.NoSecretLeaks)

	if len(inv.Predicates) == 0 {
		t.Fatal("expected at least one declarative temporal predicate")
	}

	var hasAlways, hasEventually bool
	for _, p := range inv.Predicates {
		switch p.Kind {
		case "always":
			hasAlways = true
		case "eventually":
			hasEventually = true
			if p.WithinTurns <= 0 {
				t.Errorf("eventually predicate %q should set within_turns > 0, got %d", p.Name, p.WithinTurns)
			}
		}
	}
	if !hasAlways {
		t.Error("expected at least one 'always' temporal predicate")
	}
	if !hasEventually {
		t.Error("expected at least one 'eventually' temporal predicate")
	}
}

func TestWebMCPStudioFeatureLoadsDirectly(t *testing.T) {
	t.Parallel()

	manifest, err := suite.LoadTarget("webmcp-studio.feature", "")
	if err != nil {
		t.Fatalf("LoadTarget(webmcp-studio.feature) failed: %v", err)
	}
	if len(manifest.Scenarios) != 3 {
		t.Fatalf("got %d scenarios from webmcp-studio.feature, want 3", len(manifest.Scenarios))
	}
}
