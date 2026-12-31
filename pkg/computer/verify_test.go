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
	"context"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/gherkin"
	"google.golang.org/genai"
)

func TestParseVerificationJSON_StrictPassSemantics(t *testing.T) {
	expected := []gherkin.Step{
		{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "the board contains 3 watercolor assets"},
		{Kind: gherkin.StepKindOutcome, Keyword: "And", Text: "the server logs an INFO line for each tool call"},
	}

	t.Run("all_pass", func(t *testing.T) {
		raw := `{
			"passed": true,
			"summary": "All criteria met.",
			"steps": [
				{"step": "Then the board contains 3 watercolor assets", "status": "pass", "evidence": "3 watercolor thumbnails visible"},
				{"step": "And the server logs an INFO line for each tool call", "status": "pass", "evidence": "Visible in audit panel"}
			]
		}`
		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON error: %v", err)
		}
		if !rep.Passed {
			t.Errorf("Passed = false, want true")
		}
		if rep.HasUnverifiable {
			t.Errorf("HasUnverifiable = true, want false")
		}
		if len(rep.Steps) != 2 || rep.Steps[0].Status != StepVerdictPass || rep.Steps[1].Status != StepVerdictPass {
			t.Errorf("unexpected steps: %+v", rep.Steps)
		}
	})

	t.Run("pass_with_unverifiable_backend_log_assertion", func(t *testing.T) {
		raw := `{
			"passed": true,
			"summary": "Browser UI passed; backend INFO log assertion is not observable from browser.",
			"steps": [
				{"step": "Then the board contains 3 watercolor assets", "status": "pass", "evidence": "describe_board returned 3 watercolor assets"},
				{"step": "And the server logs an INFO line for each tool call", "status": "unverifiable", "evidence": "Server stdout/INFO logs are not observable from browser DOM or screenshot"}
			]
		}`
		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON error: %v", err)
		}
		if !rep.Passed {
			t.Errorf("Passed = false, want true when zero steps fail")
		}
		if !rep.HasUnverifiable {
			t.Errorf("HasUnverifiable = false, want true")
		}
		if rep.Steps[1].Status != StepVerdictUnverifiable {
			t.Errorf("step[1].Status = %q, want %q", rep.Steps[1].Status, StepVerdictUnverifiable)
		}
	})

	t.Run("single_fail_overrides_misleading_top_level_passed_true", func(t *testing.T) {
		raw := `{
			"passed": true,
			"summary": "Looks mostly fine",
			"steps": [
				{"step": "Then the board contains 3 watercolor assets", "status": "fail", "evidence": "Only 1 asset rendered on board"},
				{"step": "And the server logs an INFO line for each tool call", "status": "unverifiable", "evidence": "Backend logs not visible"}
			]
		}`
		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON error: %v", err)
		}
		if rep.Passed {
			t.Fatalf("Passed = true, want false when any step has status fail")
		}
		if !rep.HasUnverifiable {
			t.Errorf("HasUnverifiable = false, want true")
		}
	})

	t.Run("omitted_expected_step_forces_fail", func(t *testing.T) {
		raw := `{
			"passed": true,
			"summary": "Checked first step only",
			"steps": [
				{"step": "Then the board contains 3 watercolor assets", "status": "pass", "evidence": "3 assets visible"}
			]
		}`
		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON error: %v", err)
		}
		if rep.Passed {
			t.Fatalf("Passed = true, want false when an expected Then step was omitted")
		}
		if len(rep.Steps) != 2 {
			t.Fatalf("len(Steps) = %d, want 2", len(rep.Steps))
		}
		if rep.Steps[1].Status != StepVerdictFail || !strings.Contains(rep.Steps[1].Evidence, "omitted") {
			t.Errorf("expected omitted step to be marked fail, got %+v", rep.Steps[1])
		}
	})

	t.Run("legacy_boolean_passed_and_unknown_status_handling", func(t *testing.T) {
		raw := `{
			"passed": true,
			"steps": [
				{"step": "the board contains 3 watercolor assets", "passed": true, "evidence": "3 visible"},
				{"step": "the server logs an INFO line for each tool call", "status": "bogus_status", "evidence": "hmm"}
			]
		}`
		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON error: %v", err)
		}
		if rep.Steps[0].Status != StepVerdictPass {
			t.Errorf("step[0].Status = %q, want pass", rep.Steps[0].Status)
		}
		if rep.Steps[1].Status != StepVerdictFail {
			t.Errorf("step[1].Status = %q, want fail for unrecognized status", rep.Steps[1].Status)
		}
		if rep.Passed {
			t.Errorf("Passed = true, want false when step status is unrecognized")
		}
	})
}

func TestParseVerificationJSON_FencedProseAndMalformedFallback(t *testing.T) {
	expected := []gherkin.Step{
		{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "a confirmation toast appears"},
	}

	t.Run("markdown_json_fence", func(t *testing.T) {
		raw := "```json\n" + `{
			"passed": true,
			"summary": "Toast observed.",
			"steps": [
				{"step": "Then a confirmation toast appears", "status": "PASS", "evidence": "Toast text 'Saved!' visible at bottom-right"}
			]
		}` + "\n```"

		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON(fenced) error: %v", err)
		}
		if !rep.Passed || len(rep.Steps) != 1 || rep.Steps[0].Status != StepVerdictPass {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("prose_wrapped_with_braces_in_evidence", func(t *testing.T) {
		raw := `Here is my independent evaluation:
		{
			"passed": true,
			"summary": "Confirmed via JSON payload.",
			"steps": [
				{"step": "Then a confirmation toast appears", "status": "pass", "evidence": "Tool returned {\"toast\": \"ok\"} and banner is rendered"}
			]
		}
		Hope that helps!`

		rep, err := ParseVerificationJSON(raw, expected)
		if err != nil {
			t.Fatalf("ParseVerificationJSON(prose) error: %v", err)
		}
		if !rep.Passed || len(rep.Steps) != 1 || rep.Steps[0].Status != StepVerdictPass {
			t.Fatalf("unexpected report: %+v", rep)
		}
		if !strings.Contains(rep.Steps[0].Evidence, `{"toast": "ok"}`) {
			t.Errorf("evidence mangled: %q", rep.Steps[0].Evidence)
		}
	})

	t.Run("malformed_json_returns_failed_fallback_and_error", func(t *testing.T) {
		raw := "Sorry, I cannot produce JSON right now {broken"
		rep, err := ParseVerificationJSON(raw, expected)
		if err == nil {
			t.Fatalf("expected non-nil error for malformed JSON")
		}
		if rep == nil {
			t.Fatalf("expected non-nil fallback VerificationReport on malformed JSON")
		}
		if rep.Passed {
			t.Errorf("fallback Passed = true, want false")
		}
		if rep.RawResponse != raw {
			t.Errorf("fallback RawResponse = %q, want %q", rep.RawResponse, raw)
		}
		if len(rep.Steps) != 1 || rep.Steps[0].Status != StepVerdictFail {
			t.Errorf("expected fallback step marked fail, got %+v", rep.Steps)
		}
	})

	t.Run("empty_response_returns_failed_fallback_and_error", func(t *testing.T) {
		rep, err := ParseVerificationJSON("   ", expected)
		if err == nil {
			t.Fatalf("expected error on empty response")
		}
		if rep == nil || rep.Passed {
			t.Fatalf("expected failed fallback report, got %+v", rep)
		}
	})
}

func TestBuildVerificationConfig_ReadOnly(t *testing.T) {
	cfg := buildVerificationConfig()
	if len(cfg.Tools) != 0 {
		t.Fatalf("verification config MUST have zero tools (read-only), got %d", len(cfg.Tools))
	}
	if cfg.ResponseMIMEType != "application/json" {
		t.Errorf("ResponseMIMEType = %q, want application/json", cfg.ResponseMIMEType)
	}
	if cfg.ResponseSchema == nil {
		t.Fatalf("ResponseSchema is nil, want structured schema")
	}
	stepsProp := cfg.ResponseSchema.Properties["steps"]
	if stepsProp == nil || stepsProp.Items == nil {
		t.Fatalf("ResponseSchema missing steps.items")
	}
	statusProp := stepsProp.Items.Properties["status"]
	if statusProp == nil || len(statusProp.Enum) != 3 {
		t.Fatalf("ResponseSchema missing 3-value status enum: %+v", statusProp)
	}
}

func TestBuildVerificationPrompt_FormatsStepsAndRedactsSecrets(t *testing.T) {
	rawSecret := "AIza-VERIFY-PROMPT-SECRET-42"
	store, err := NewSecretStore(map[string]string{"GEMINI_API_KEY": rawSecret})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	outcomes := []gherkin.Step{
		{
			Kind:    gherkin.StepKindOutcome,
			Keyword: "Then",
			Text:    "the transformed assets match the table",
			DataTable: [][]string{
				{"tool", "status"},
				{"watercolor", "done"},
			},
			DocString: &gherkin.DocString{
				MediaType: "json",
				Content:   `{"expected": true}`,
			},
		},
	}

	prompt := buildVerificationPrompt(
		outcomes,
		"AXT node with "+rawSecret,
		"https://example.test/?key="+rawSecret,
		"Called tool with "+rawSecret,
		store,
	)

	if strings.Contains(prompt, rawSecret) {
		t.Fatalf("RAW SECRET LEAKED INTO VERIFICATION PROMPT: %s", prompt)
	}
	if !strings.Contains(prompt, "[REDACTED:GEMINI_API_KEY]") {
		t.Errorf("expected redacted placeholder in verification prompt")
	}
	if !strings.Contains(prompt, "| watercolor | done |") {
		t.Errorf("expected DataTable row in verification prompt")
	}
	if !strings.Contains(prompt, `{"expected": true}`) {
		t.Errorf("expected DocString content in verification prompt")
	}
}

func TestExtractVerificationResponseText_SkipsThoughts(t *testing.T) {
	resp := &genai.GenerateContentResponse{
		Candidates: []*genai.Candidate{
			{
				Content: &genai.Content{
					Parts: []*genai.Part{
						{Text: "Let me inspect the screenshot carefully...", Thought: true},
						{Text: `{"passed": true, "summary": "ok", "steps": []}`},
					},
				},
			},
		},
	}

	got := extractVerificationResponseText(resp)
	if strings.Contains(got, "Let me inspect") {
		t.Fatalf("thought part leaked into verification JSON text: %q", got)
	}
	if got != `{"passed": true, "summary": "ok", "steps": []}` {
		t.Fatalf("unexpected extracted text: %q", got)
	}
}

func TestVerifyThenSteps_EdgeCases(t *testing.T) {
	t.Run("empty_outcomes_short_circuits_pass", func(t *testing.T) {
		rep, err := VerifyThenSteps(context.Background(), nil, "", nil, nil, "", "", "", nil)
		if err != nil {
			t.Fatalf("VerifyThenSteps(empty) error: %v", err)
		}
		if !rep.Passed || rep.HasUnverifiable {
			t.Fatalf("VerifyThenSteps(empty) = %+v, want Passed=true", rep)
		}
	})

	t.Run("nil_client_with_outcomes_returns_error", func(t *testing.T) {
		outcomes := []gherkin.Step{{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "something happens"}}
		_, err := VerifyThenSteps(context.Background(), nil, "", outcomes, nil, "", "", "", nil)
		if err == nil {
			t.Fatalf("expected error when client is nil")
		}
	})
}

func TestSelectVerificationKeyframes(t *testing.T) {
	frames := []VerificationKeyframe{
		{Turn: 2, Label: "baseline after wait", Screenshot: []byte("img-baseline"), AXT: `[{"role":"button"}]`},
		{Turn: 3, Label: "after click", Screenshot: []byte("img-selected")},
		{Turn: 4, Label: "after click dup", Screenshot: []byte("img-selected")}, // identical to turn 3 -> deduped
		{Turn: 5, Label: "after drag", Screenshot: []byte("img-resized-1")},
		{Turn: 6, Label: "after drag 2", Screenshot: []byte("img-resized-2")},
		{Turn: 7, Label: "final state", Screenshot: []byte("img-final")},
	}

	got := SelectVerificationKeyframes(frames, 4)
	if len(got) != 4 {
		t.Fatalf("SelectVerificationKeyframes returned %d frames, want 4", len(got))
	}
	if got[0].Turn != 2 || got[0].Label != "baseline after wait" {
		t.Errorf("first frame = %+v, want Turn 2 baseline", got[0])
	}
	if got[len(got)-1].Turn != 7 || got[len(got)-1].Label != "final state" {
		t.Errorf("last frame = %+v, want Turn 7 final state", got[len(got)-1])
	}
	// Duplicate turn 4 should not appear twice.
	for i := 1; i < len(got); i++ {
		if string(got[i].Screenshot) == string(got[i-1].Screenshot) {
			t.Errorf("adjacent duplicate screenshot at index %d", i)
		}
	}
}

func TestBuildVerificationPromptWithContext_IncludesInvariantsAndKeyframes(t *testing.T) {
	outcomes := []gherkin.Step{
		{Kind: gherkin.StepKindOutcome, Keyword: "Then", Text: "nodes reflow with no console errors"},
	}
	vctx := VerifyContext{
		FinalURL:      "http://localhost:5173/examples/auto-layout/index.html",
		FinalAXT:      `[{"role":"combobox","name":"Strategy","value":"Organic"}]`,
		ActionSummary: "Turn 1: navigate\nTurn 3: select_option",
		InvariantReport: &InvariantReport{
			Passed:    true,
			ChecksRun: 12,
		},
	}
	keyframes := []VerificationKeyframe{
		{Turn: 2, Label: "baseline after wait", URL: vctx.FinalURL, Screenshot: []byte("b"), AXT: `[{"role":"combobox","value":"Hierarchical"}]`},
		{Turn: 4, Label: "final state", URL: vctx.FinalURL, Screenshot: []byte("f"), AXT: vctx.FinalAXT},
	}

	prompt := buildVerificationPromptWithContext(outcomes, vctx, keyframes, nil)
	for _, want := range []string{
		"2 chronological keyframe screenshots",
		"Browser Runtime Invariants (Layer 1 CDP Monitor)",
		"PASSED (12 runtime checks run; 0 uncaught JS exceptions, 0 browser console errors",
		"Attached Visual Keyframes (Chronological Order)",
		"Keyframe 1 of 2 — Turn 2: baseline after wait",
		"Keyframe 1 Accessibility Tree (Turn 2 — baseline after wait)",
		"Hierarchical",
		"Final Accessibility Tree (AXT)",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("verification prompt missing %q:\n%s", want, prompt)
		}
	}
}
