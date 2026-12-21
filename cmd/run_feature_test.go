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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testFeatureContent = `
Feature: Testserver Smoke
  Background:
    Given the browser navigates to "http://localhost:8080"

  @smoke @offline
  Scenario: Click basic button
    When I click the "Click Me" button
    Then the status text updates

  @slow @live
  Scenario: Slow scenario
    When I wait for the dashboard
    Then the dashboard loads
`

func TestResolveRunPromptAndMode(t *testing.T) {
	featureFile := filepath.Join(t.TempDir(), "smoke.feature")
	if err := os.WriteFile(featureFile, []byte(testFeatureContent), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	t.Run("raw_prompt_passthrough", func(t *testing.T) {
		gotPrompt, gotMode, sc, err := resolveRunPromptAndMode("Do something", "", "", "", "default", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotPrompt != "Do something" || gotMode != "default" || sc != nil {
			t.Errorf("got (%q, %q, %v), want (Do something, default, nil)", gotPrompt, gotMode, sc)
		}
	})

	t.Run("mutual_exclusivity_and_required_checks", func(t *testing.T) {
		if _, _, _, err := resolveRunPromptAndMode("hi", featureFile, "", "", "default", false); err == nil {
			t.Error("expected error when both --prompt and --feature are set")
		}
		if _, _, _, err := resolveRunPromptAndMode("", "", "", "", "default", false); err == nil {
			t.Error("expected error when neither --prompt nor --feature is set")
		}
		if _, _, _, err := resolveRunPromptAndMode("hi", "", "Click", "", "default", false); err == nil {
			t.Error("expected error when --scenario is set without --feature")
		}
		if _, _, _, err := resolveRunPromptAndMode("hi", "", "", "@smoke", "default", false); err == nil {
			t.Error("expected error when --tags is set without --feature")
		}
	})

	t.Run("feature_selects_by_tags_and_defaults_to_bdd_mode", func(t *testing.T) {
		gotPrompt, gotMode, sc, err := resolveRunPromptAndMode("", featureFile, "", "@offline", "default", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotMode != "bdd" {
			t.Errorf("mode = %q, want bdd", gotMode)
		}
		if sc == nil || sc.Name != "Click basic button" {
			t.Fatalf("selected scenario = %+v, want Click basic button", sc)
		}
		if !strings.Contains(gotPrompt, "## Setup (Given)") ||
			!strings.Contains(gotPrompt, `Click Me`) ||
			!strings.Contains(gotPrompt, "## Expected Outcomes (Then)") {
			t.Errorf("unexpected compiled prompt:\n%s", gotPrompt)
		}
	})

	t.Run("explicit_mode_flag_is_preserved", func(t *testing.T) {
		_, gotMode, _, err := resolveRunPromptAndMode("", featureFile, "Click basic button", "", "audit", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotMode != "audit" {
			t.Errorf("mode = %q, want audit when --mode explicitly set", gotMode)
		}
	})

	t.Run("ambiguous_multi_scenario_file_fails_fast", func(t *testing.T) {
		_, _, _, err := resolveRunPromptAndMode("", featureFile, "", "", "default", false)
		if err == nil {
			t.Fatal("expected error when multiple scenarios match without filter")
		}
		if !strings.Contains(err.Error(), "multiple scenarios (2) matched") {
			t.Errorf("unexpected error message: %v", err)
		}
	})
}
