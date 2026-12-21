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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/ghchinoy/riptide/pkg/gherkin"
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

func TestResolveVerificationOptions(t *testing.T) {
	scenarioWithThen := &gherkin.Scenario{
		Name: "Click basic button",
		Steps: []gherkin.Step{
			{Kind: gherkin.StepKindContext, Keyword: "Given", Text: "the page is open"},
			{Kind: gherkin.StepKindAction, Keyword: "When", Text: "I click Submit"},
			{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "the banner says Saved"},
			{Kind: gherkin.StepKindOutcome, Keyword: "And", Text: "the form clears"},
		},
	}
	scenarioWithoutThen := &gherkin.Scenario{
		Name: "Navigate only",
		Steps: []gherkin.Step{
			{Kind: gherkin.StepKindContext, Keyword: "Given", Text: "the page is open"},
			{Kind: gherkin.StepKindAction, Keyword: "When", Text: "I scroll down"},
		},
	}

	t.Run("prompt_defaults_disable_invariants_and_verify", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(nil, false, false, true)
		if inv != nil {
			t.Errorf("expected nil invariants for raw --prompt by default, got %+v", inv)
		}
		if len(outcomes) != 0 {
			t.Errorf("expected no verify outcomes for raw --prompt, got %+v", outcomes)
		}
	})

	t.Run("prompt_with_explicit_invariants_true", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(nil, true, true, true)
		if inv == nil || !inv.NoUncaughtExceptions || !inv.NoConsoleErrors || !inv.NoSecretLeaks {
			t.Errorf("expected default InvariantConfig when --invariants=true, got %+v", inv)
		}
		if len(outcomes) != 0 {
			t.Errorf("expected no verify outcomes for raw --prompt, got %+v", outcomes)
		}
	})

	t.Run("feature_defaults_enable_invariants_and_verify", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(scenarioWithThen, false, false, true)
		if inv == nil || !inv.NoUncaughtExceptions || !inv.NoConsoleErrors || !inv.NoSecretLeaks {
			t.Errorf("expected default InvariantConfig for --feature by default, got %+v", inv)
		}
		if len(outcomes) != 2 {
			t.Fatalf("len(outcomes) = %d, want 2", len(outcomes))
		}
		if outcomes[0].Text != "the banner says Saved" || outcomes[1].Text != "the form clears" {
			t.Errorf("unexpected outcomes: %+v", outcomes)
		}
	})

	t.Run("feature_with_explicit_invariants_false", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(scenarioWithThen, false, true, true)
		if inv != nil {
			t.Errorf("expected nil invariants when --invariants=false explicitly passed, got %+v", inv)
		}
		if len(outcomes) != 2 {
			t.Errorf("expected verify outcomes to remain enabled, got %d", len(outcomes))
		}
	})

	t.Run("feature_with_verify_false", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(scenarioWithThen, false, false, false)
		if inv == nil {
			t.Error("expected invariants enabled by default for --feature")
		}
		if len(outcomes) != 0 {
			t.Errorf("expected no verify outcomes when --verify=false, got %+v", outcomes)
		}
	})

	t.Run("feature_without_then_steps_ignores_verify", func(t *testing.T) {
		inv, outcomes := resolveVerificationOptions(scenarioWithoutThen, false, false, true)
		if inv == nil {
			t.Error("expected invariants enabled by default for --feature")
		}
		if len(outcomes) != 0 {
			t.Errorf("expected no verify outcomes when scenario has no Then steps, got %+v", outcomes)
		}
	})

	t.Run("run_command_registers_invariants_and_verify_flags", func(t *testing.T) {
		invFlag := runCmd.Flags().Lookup("invariants")
		if invFlag == nil || invFlag.DefValue != "false" {
			t.Errorf("--invariants flag = %+v, want default false", invFlag)
		}
		verFlag := runCmd.Flags().Lookup("verify")
		if verFlag == nil || verFlag.DefValue != "true" {
			t.Errorf("--verify flag = %+v, want default true", verFlag)
		}
	})
}

func TestFormatVerificationSummaryAndJSON(t *testing.T) {
	t.Run("human_summary_pass_with_unverifiable", func(t *testing.T) {
		sv := &computer.SessionVerification{
			Passed: true,
			Invariants: &computer.InvariantReport{
				Passed:    true,
				ChecksRun: 6,
			},
			Verification: &computer.VerificationReport{
				Passed:          true,
				HasUnverifiable: true,
				Summary:         "1 passed, 1 unverifiable.",
				Steps: []computer.StepVerdict{
					{
						Step:     "Then the status banner reads Saved",
						Status:   computer.StepVerdictPass,
						Evidence: "Banner displays 'Saved' in screenshot.",
					},
					{
						Step:     "And the server logs an audit entry",
						Status:   computer.StepVerdictUnverifiable,
						Evidence: "Server INFO logs are not observable from the browser.",
					},
				},
			},
		}

		out := formatVerificationSummary(sv)
		for _, want := range []string{
			"Verification Verdict:",
			"PASS",
			"Layer 1 — Invariants:",
			"6 checks run",
			"Layer 3 — Then Outcomes:",
			"PASS (with unverifiable)",
			"[PASS]",
			"Then the status banner reads Saved",
			"Banner displays 'Saved' in screenshot.",
			"[UNVERIFIABLE]",
			"And the server logs an audit entry",
			"Server INFO logs are not observable from the browser.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("summary missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("human_summary_fail_with_violations_and_failed_step", func(t *testing.T) {
		sv := &computer.SessionVerification{
			Passed: false,
			Error:  "verification fallback triggered",
			Invariants: &computer.InvariantReport{
				Passed:    false,
				ChecksRun: 3,
				Violations: []computer.InvariantViolation{
					{
						Kind:    computer.InvariantUncaughtException,
						Name:    "no_uncaught_exceptions",
						Turn:    2,
						Message: "TypeError: boom",
						URL:     "http://localhost:8080/app.js",
					},
				},
			},
			Verification: &computer.VerificationReport{
				Passed:  false,
				Summary: "1 failed.",
				Steps: []computer.StepVerdict{
					{
						Step:     "Then the cart shows 2 items",
						Status:   computer.StepVerdictFail,
						Evidence: "Cart badge displays 0.",
					},
				},
			},
		}

		out := formatVerificationSummary(sv)
		for _, want := range []string{
			"Verification Verdict:",
			"FAIL",
			"verification fallback triggered",
			"1 violation(s), 3 checks run",
			"(turn 2) uncaught_exception (no_uncaught_exceptions): TypeError: boom [http://localhost:8080/app.js]",
			"[FAIL]",
			"Then the cart shows 2 items",
			"Cart badge displays 0.",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("failure summary missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("json_output_roundtrip", func(t *testing.T) {
		sv := &computer.SessionVerification{
			Passed: true,
			Invariants: &computer.InvariantReport{
				Passed:    true,
				ChecksRun: 2,
			},
			Verification: &computer.VerificationReport{
				Passed:  true,
				Summary: "All steps passed.",
				Steps: []computer.StepVerdict{
					{Step: "Then done", Status: computer.StepVerdictPass, Evidence: "confirmed"},
				},
			},
		}

		var buf bytes.Buffer
		if err := writeVerificationOutput(&buf, sv, true); err != nil {
			t.Fatalf("writeVerificationOutput JSON: %v", err)
		}
		var decoded computer.SessionVerification
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal failed: %v\noutput:\n%s", err, buf.String())
		}
		if !decoded.Passed || decoded.Invariants == nil || decoded.Verification == nil || len(decoded.Verification.Steps) != 1 {
			t.Errorf("unexpected JSON roundtrip: %+v", decoded)
		}
	})
}
