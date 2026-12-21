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

package computer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/gherkin"
	"google.golang.org/genai"
)

func TestBuildSystemInstructionWithOptions_BDDMode(t *testing.T) {
	defaultSI := buildSystemInstructionWithOptions(nil, "default")
	defaultText := defaultSI.Parts[0].Text
	if strings.Contains(defaultText, "The Gherkin Translation Matrix") {
		t.Error("default mode should not inject BDD skill prompt")
	}

	store, err := NewSecretStore(map[string]string{"GEMINI_API_KEY": "secret-val-123"})
	if err != nil {
		t.Fatalf("NewSecretStore failed: %v", err)
	}

	bddSI := buildSystemInstructionWithOptions(store, "bdd")
	bddText := bddSI.Parts[0].Text
	for _, want := range []string{
		"SAFETY RULES:",
		"The Gherkin Translation Matrix",
		"Expected Outcomes (Then)",
		"{{secret:GEMINI_API_KEY}}",
	} {
		if !strings.Contains(bddText, want) {
			t.Errorf("bdd system instruction missing %q", want)
		}
	}

	upperSI := buildSystemInstructionWithOptions(nil, "BDD")
	if !strings.Contains(upperSI.Parts[0].Text, "The Gherkin Translation Matrix") {
		t.Error("case-insensitive BDD mode should inject BDD skill prompt")
	}
}

func TestSessionVerification_ComputePassed(t *testing.T) {
	cases := []struct {
		name string
		sv   *SessionVerification
		want bool
	}{
		{
			name: "nil_receiver",
			sv:   nil,
			want: true,
		},
		{
			name: "both_layers_pass",
			sv: &SessionVerification{
				Invariants:   &InvariantReport{Passed: true, ChecksRun: 3},
				Verification: &VerificationReport{Passed: true, Summary: "ok"},
			},
			want: true,
		},
		{
			name: "pass_with_unverifiable_steps",
			sv: &SessionVerification{
				Invariants: &InvariantReport{Passed: true, ChecksRun: 2},
				Verification: &VerificationReport{
					Passed:          true,
					HasUnverifiable: true,
					Steps: []StepVerdict{
						{Step: "Then banner is visible", Status: StepVerdictPass, Evidence: "visible"},
						{Step: "Then server logs INFO", Status: StepVerdictUnverifiable, Evidence: "not observable"},
					},
				},
			},
			want: true,
		},
		{
			name: "invariants_fail",
			sv: &SessionVerification{
				Invariants: &InvariantReport{
					Passed: false,
					Violations: []InvariantViolation{
						{Kind: InvariantConsoleError, Name: "no_console_errors", Turn: 2, Message: "boom"},
					},
				},
				Verification: &VerificationReport{Passed: true},
			},
			want: false,
		},
		{
			name: "verification_fail",
			sv: &SessionVerification{
				Invariants:   &InvariantReport{Passed: true},
				Verification: &VerificationReport{Passed: false, Summary: "missing element"},
			},
			want: false,
		},
		{
			name: "top_level_error_fails_even_if_reports_pass",
			sv: &SessionVerification{
				Invariants:   &InvariantReport{Passed: true},
				Verification: &VerificationReport{Passed: true},
				Error:        "generate content timeout",
			},
			want: false,
		},
		{
			name: "invariants_only_pass",
			sv: &SessionVerification{
				Invariants: &InvariantReport{Passed: true, ChecksRun: 1},
			},
			want: true,
		},
		{
			name: "verification_only_fail",
			sv: &SessionVerification{
				Verification: &VerificationReport{Passed: false},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.sv.ComputePassed(); got != tc.want {
				t.Errorf("ComputePassed() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadSessionVerification_RoundtripAndRedaction(t *testing.T) {
	const rawSecret = "super-secret-token-xyz-987"
	store, err := NewSecretStore(map[string]string{"API_KEY": rawSecret})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	dir := t.TempDir()
	in := &SessionVerification{
		Invariants: &InvariantReport{
			Passed:    false,
			ChecksRun: 4,
			Violations: []InvariantViolation{
				{
					Kind:    InvariantConsoleError,
					Name:    "no_console_errors",
					Turn:    2,
					Message: "console error with [REDACTED:API_KEY]",
					Source:  "console",
				},
			},
		},
		Verification: &VerificationReport{
			Passed:          true,
			HasUnverifiable: true,
			Summary:         "verified with " + rawSecret,
			Steps: []StepVerdict{
				{Step: "Then result appears", Status: StepVerdictPass, Evidence: "saw result " + rawSecret},
				{Step: "Then backend logs audit", Status: StepVerdictUnverifiable, Evidence: "server logs not observable"},
			},
		},
		Error: "transient warning: " + rawSecret,
	}

	if err := writeSessionVerification(dir, in, store); err != nil {
		t.Fatalf("writeSessionVerification: %v", err)
	}

	rawBytes, err := os.ReadFile(filepath.Join(dir, VerificationFileName))
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", VerificationFileName, err)
	}
	if strings.Contains(string(rawBytes), rawSecret) {
		t.Fatalf("raw secret leaked into %s:\n%s", VerificationFileName, string(rawBytes))
	}
	if !strings.Contains(string(rawBytes), "[REDACTED:API_KEY]") {
		t.Errorf("expected redacted marker in %s:\n%s", VerificationFileName, string(rawBytes))
	}

	got, err := ReadSessionVerification(dir)
	if err != nil {
		t.Fatalf("ReadSessionVerification: %v", err)
	}
	if got.Passed {
		t.Errorf("got.Passed = true, want false (invariants failed and Error non-empty)")
	}
	if got.Invariants == nil || got.Invariants.ChecksRun != 4 || len(got.Invariants.Violations) != 1 {
		t.Errorf("unexpected invariants roundtrip: %+v", got.Invariants)
	}
	if got.Verification == nil || !got.Verification.HasUnverifiable || len(got.Verification.Steps) != 2 {
		t.Errorf("unexpected verification roundtrip: %+v", got.Verification)
	}
	if got.Verification.Steps[0].Status != StepVerdictPass || got.Verification.Steps[1].Status != StepVerdictUnverifiable {
		t.Errorf("unexpected step statuses: %+v", got.Verification.Steps)
	}
	if strings.Contains(got.Error, rawSecret) || !strings.Contains(got.Error, "[REDACTED:API_KEY]") {
		t.Errorf("unexpected error redaction: %q", got.Error)
	}

	// Missing file returns an error.
	if _, err := ReadSessionVerification(t.TempDir()); err == nil {
		t.Error("expected error reading missing verification.json")
	}

	// Malformed JSON returns an error.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, VerificationFileName), []byte("{bad-json"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := ReadSessionVerification(badDir); err == nil {
		t.Error("expected error reading malformed verification.json")
	}
}

func TestBuildIncompleteVerificationReport(t *testing.T) {
	outcomes := []gherkin.Step{
		{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "the banner is visible"},
		{Kind: gherkin.StepKindOutcome, Keyword: "And", Text: "the count equals 3"},
	}

	rep := buildIncompleteVerificationReport(outcomes)
	if rep.Passed {
		t.Fatal("rep.Passed = true, want false")
	}
	if rep.Summary != "session did not reach Goal Achieved" {
		t.Errorf("rep.Summary = %q, want %q", rep.Summary, "session did not reach Goal Achieved")
	}
	if len(rep.Steps) != 2 {
		t.Fatalf("len(rep.Steps) = %d, want 2", len(rep.Steps))
	}
	for i, st := range rep.Steps {
		if st.Status != StepVerdictFail {
			t.Errorf("step[%d].Status = %q, want fail", i, st.Status)
		}
	}
}

func TestFormatActionSummary_RedactsSecrets(t *testing.T) {
	const rawSecret = "secret-password-42"
	store, err := NewSecretStore(map[string]string{"PASS": rawSecret})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	fc := &genai.FunctionCall{
		Name: "webmcp_execute_tool",
		Args: map[string]any{
			"name":      "describe_board",
			"arguments": map[string]any{"token": rawSecret},
		},
	}
	res := map[string]any{
		"url":    "https://example.test/?k=" + rawSecret,
		"output": map[string]any{"assets": 3},
	}

	got := formatActionSummary(2, fc, "webmcp_execute_tool", res, nil, store)
	if strings.Contains(got, rawSecret) {
		t.Fatalf("action summary leaked raw secret: %s", got)
	}
	for _, want := range []string{"Turn 2: webmcp_execute_tool", "describe_board", "[REDACTED:PASS]", `"assets":3`} {
		if !strings.Contains(got, want) {
			t.Errorf("action summary missing %q: %s", want, got)
		}
	}

	errSummary := formatActionSummary(3, fc, "click_at", nil, errors.New("failed with "+rawSecret), store)
	if strings.Contains(errSummary, rawSecret) || !strings.Contains(errSummary, "[REDACTED:PASS]") {
		t.Errorf("error action summary redaction failed: %s", errSummary)
	}
}
