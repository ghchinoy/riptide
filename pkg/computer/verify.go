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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ghchinoy/riptide/pkg/gherkin"
	"google.golang.org/genai"
)

const (
	verifyTurnTimeout       = 60 * time.Second
	maxVerifyAXTChars       = 24000
	maxVerifyKeyframeAXT    = 8000
	maxVerifySummary        = 16000
	maxVerifyKeyframes      = 4
)

// VerificationKeyframe captures a labeled browser state snapshot at a key
// boundary during a session (baseline post-navigation/settle, intermediate
// state-mutating interactions, and terminal state) so Layer 3 can accurately
// verify multi-phase Gherkin scenarios and before/after visual deltas.
type VerificationKeyframe struct {
	Turn       int    `json:"turn"`
	Label      string `json:"label"`
	URL        string `json:"url,omitempty"`
	Screenshot []byte `json:"-"`
	AXT        string `json:"-"`
}

// VerifyContext bundles the empirical evidence passed to Layer 3 verification:
// chronological keyframes, terminal browser state, redacted action timeline,
// and optional Layer 1 CDP runtime invariant telemetry.
type VerifyContext struct {
	Keyframes       []VerificationKeyframe
	FinalScreenshot []byte
	FinalAXT        string
	FinalURL        string
	ActionSummary   string
	InvariantReport *InvariantReport
}

// StepVerdictStatus classifies the verification outcome of a single Gherkin Then step.
type StepVerdictStatus string

const (
	// StepVerdictPass indicates positive empirical evidence from the browser state
	// (screenshot, AXT, URL, or action summary) confirming the Then step.
	StepVerdictPass StepVerdictStatus = "pass"
	// StepVerdictFail indicates direct empirical evidence contradicting the Then step
	// or showing the expected browser state was not achieved.
	StepVerdictFail StepVerdictStatus = "fail"
	// StepVerdictUnverifiable indicates the assertion cannot be observed from the
	// browser surface (for example, backend server INFO logs or out-of-band systems).
	StepVerdictUnverifiable StepVerdictStatus = "unverifiable"
)

// StepVerdict holds the structured verdict and observed evidence for one Then step.
type StepVerdict struct {
	Step     string            `json:"step"`
	Status   StepVerdictStatus `json:"status"`
	Evidence string            `json:"evidence"`
}

// VerificationReport is the Layer 3 post-action structured verification result.
// Passed is true iff zero evaluated steps have Status == StepVerdictFail (and no
// expected steps were omitted). HasUnverifiable is true when one or more steps
// were marked StepVerdictUnverifiable so callers can distinguish clean passes
// from partial-observability passes.
type VerificationReport struct {
	Passed          bool          `json:"passed"`
	HasUnverifiable bool          `json:"has_unverifiable"`
	Steps           []StepVerdict `json:"steps"`
	Summary         string        `json:"summary"`
	RawResponse     string        `json:"raw_response,omitempty"`
}

const verificationSystemInstruction = `You are a strict, independent QA verification oracle evaluating Gherkin "Then" acceptance criteria after a browser test session has finished.

Rules:
1. You are READ-ONLY. You cannot take actions or modify the browser.
2. Evaluate EACH expected "Then" step strictly against ALL provided empirical evidence: the chronological labeled keyframe screenshots and AXTs (from initial baseline through intermediate transitions to the final state), the final URL, the action summary, and the Layer 1 CDP Browser Runtime Invariants report (when present).
3. Multi-phase & delta awareness:
   - Evaluate early/pre-condition "Then" steps (e.g. "before clicking...", "initially...", or a Then step that preceded a later When step) against the corresponding earlier keyframe(s) captured before those later actions occurred.
   - Evaluate before/after delta assertions (e.g. "reflows into a distinct layout", "visibly wider and taller than before") by directly comparing the earlier baseline/pre-action keyframe screenshot against the later/final screenshot.
   - Evaluate browser runtime assertions such as "no console errors" or "no uncaught exceptions" against the Layer 1 CDP Browser Runtime Invariants report when provided.
4. Assign one of three exact statuses to every step:
   - "pass": The provided evidence directly confirms the expectation was met at the relevant point in the timeline.
   - "fail": The provided evidence contradicts the expectation, shows an error/missing UI state, or confirms a required browser-observable outcome did not occur.
   - "unverifiable": The expectation asserts something genuinely outside browser & CDP observability (for example, backend server-side INFO logs, database internals, or external API telemetry) or lacks a required snapshot. NEVER fabricate "pass" or conflate with "fail" for unobservable backend assertions — mark them "unverifiable" and explain why.
5. Preserve the exact text of each expected step in the output array and evaluate every step.
6. Cite specific, concrete observed evidence (keyframe turn/label, UI text, visual comparison, counts, URL, invariant report, tool outputs) for every verdict.
7. Return ONLY valid JSON matching the requested schema.`

// VerifyThenSteps executes a single read-only Layer 3 GenerateContent turn (with
// NO state-mutating tools and ResponseMIMEType="application/json") evaluating
// each Gherkin Then outcome against the final browser state and action summary.
// Callers with chronological keyframes and Layer 1 invariant telemetry should
// prefer VerifyThenStepsWithContext.
func VerifyThenSteps(
	ctx context.Context,
	client *genai.Client,
	modelName string,
	outcomes []gherkin.Step,
	screenshot []byte,
	axt string,
	finalURL string,
	actionSummary string,
	secrets *SecretStore,
) (*VerificationReport, error) {
	return VerifyThenStepsWithContext(ctx, client, modelName, outcomes, VerifyContext{
		FinalScreenshot: screenshot,
		FinalAXT:        axt,
		FinalURL:        finalURL,
		ActionSummary:   actionSummary,
	}, secrets)
}

// VerifyThenStepsWithContext executes a single read-only Layer 3 GenerateContent
// turn evaluating each Gherkin Then outcome against chronological keyframe
// snapshots, terminal browser state, action summary, and Layer 1 CDP invariants.
func VerifyThenStepsWithContext(
	ctx context.Context,
	client *genai.Client,
	modelName string,
	outcomes []gherkin.Step,
	vctx VerifyContext,
	secrets *SecretStore,
) (*VerificationReport, error) {
	if len(outcomes) == 0 {
		return &VerificationReport{
			Passed:  true,
			Summary: "No Then steps to verify.",
		}, nil
	}
	if client == nil {
		return nil, fmt.Errorf("verify then steps: genai client is nil")
	}
	if strings.TrimSpace(modelName) == "" {
		modelName = DefaultModelName
	}

	selected := buildVerificationKeyframeTimeline(vctx)
	promptText := buildVerificationPromptWithContext(outcomes, vctx, selected, secrets)
	parts := []*genai.Part{
		{Text: promptText},
	}

	redact := func(s string) string {
		if secrets == nil {
			return s
		}
		return secrets.RedactString(s)
	}
	if len(selected) > 0 {
		for idx, kf := range selected {
			if len(kf.Screenshot) == 0 {
				continue
			}
			labelLine := fmt.Sprintf("[Keyframe %d of %d — Turn %d: %s", idx+1, len(selected), kf.Turn, redact(kf.Label))
			if u := strings.TrimSpace(redact(kf.URL)); u != "" {
				labelLine += " | URL: " + u
			}
			labelLine += "]"
			parts = append(parts,
				&genai.Part{Text: labelLine},
				genai.NewPartFromBytes(kf.Screenshot, "image/png"),
			)
		}
	} else if len(vctx.FinalScreenshot) > 0 {
		parts = append(parts, genai.NewPartFromBytes(vctx.FinalScreenshot, "image/png"))
	}

	contents := []*genai.Content{
		{
			Role:  "user",
			Parts: parts,
		},
	}

	cfg := buildVerificationConfig()

	reqCtx, cancel := context.WithTimeout(ctx, verifyTurnTimeout)
	defer cancel()

	resp, err := client.Models.GenerateContent(reqCtx, modelName, contents, cfg)
	if err != nil {
		return nil, fmt.Errorf("verify then steps: generate content failed: %w", err)
	}

	raw := extractVerificationResponseText(resp)
	if secrets != nil {
		raw = secrets.RedactString(raw)
	}

	report, parseErr := ParseVerificationJSON(raw, outcomes)
	if report != nil && secrets != nil {
		redactVerificationReport(report, secrets)
	}
	if parseErr != nil {
		return report, fmt.Errorf("verify then steps: %w", parseErr)
	}
	return report, nil
}

// SelectVerificationKeyframes bounds a chronological slice of keyframes to at
// most maxFrames, always preserving the earliest baseline frame and the latest
// terminal frame while evenly sampling intermediate transition frames.
func SelectVerificationKeyframes(all []VerificationKeyframe, maxFrames int) []VerificationKeyframe {
	if maxFrames <= 0 {
		maxFrames = maxVerifyKeyframes
	}
	var nonEmpty []VerificationKeyframe
	for _, kf := range all {
		if len(kf.Screenshot) == 0 {
			continue
		}
		if len(nonEmpty) > 0 && bytes.Equal(nonEmpty[len(nonEmpty)-1].Screenshot, kf.Screenshot) {
			// Adjacent frame is visually identical; keep the earlier baseline label
			// unless the new frame is explicitly marked final (in which case update
			// the terminal metadata).
			if strings.HasPrefix(strings.ToLower(kf.Label), "final") {
				nonEmpty[len(nonEmpty)-1].Label = kf.Label
				nonEmpty[len(nonEmpty)-1].Turn = kf.Turn
				if kf.AXT != "" {
					nonEmpty[len(nonEmpty)-1].AXT = kf.AXT
				}
				if kf.URL != "" {
					nonEmpty[len(nonEmpty)-1].URL = kf.URL
				}
			}
			continue
		}
		nonEmpty = append(nonEmpty, kf)
	}
	if len(nonEmpty) <= maxFrames {
		return nonEmpty
	}
	if maxFrames == 1 {
		return []VerificationKeyframe{nonEmpty[len(nonEmpty)-1]}
	}
	if maxFrames == 2 {
		return []VerificationKeyframe{nonEmpty[0], nonEmpty[len(nonEmpty)-1]}
	}

	out := make([]VerificationKeyframe, 0, maxFrames)
	out = append(out, nonEmpty[0])
	midSlots := maxFrames - 2
	midPool := nonEmpty[1 : len(nonEmpty)-1]
	for i := 0; i < midSlots; i++ {
		idx := (i * len(midPool)) / midSlots
		out = append(out, midPool[idx])
	}
	out = append(out, nonEmpty[len(nonEmpty)-1])
	return out
}

func buildVerificationKeyframeTimeline(vctx VerifyContext) []VerificationKeyframe {
	frames := make([]VerificationKeyframe, 0, len(vctx.Keyframes)+1)
	frames = append(frames, vctx.Keyframes...)
	if len(vctx.FinalScreenshot) > 0 {
		finalTurn := 0
		if len(frames) > 0 {
			finalTurn = frames[len(frames)-1].Turn
		}
		frames = append(frames, VerificationKeyframe{
			Turn:       finalTurn,
			Label:      "final state",
			URL:        vctx.FinalURL,
			Screenshot: vctx.FinalScreenshot,
			AXT:        vctx.FinalAXT,
		})
	}
	return SelectVerificationKeyframes(frames, maxVerifyKeyframes)
}

// buildVerificationConfig constructs the strictly read-only GenerateContentConfig
// (zero tools, JSON MIME type + explicit schema, temperature 0).
func buildVerificationConfig() *genai.GenerateContentConfig {
	temp := float32(0.0)
	return &genai.GenerateContentConfig{
		SystemInstruction: &genai.Content{
			Parts: []*genai.Part{{Text: verificationSystemInstruction}},
		},
		Temperature:      &temp,
		Tools:            nil, // Explicitly read-only: no tools enabled.
		ResponseMIMEType: "application/json",
		ResponseSchema:   verificationResponseSchema(),
	}
}

func verificationResponseSchema() *genai.Schema {
	return &genai.Schema{
		Type: genai.TypeObject,
		Properties: map[string]*genai.Schema{
			"passed": {
				Type:        genai.TypeBoolean,
				Description: "True iff zero steps have status 'fail'.",
			},
			"summary": {
				Type:        genai.TypeString,
				Description: "Concise overall summary of the verification findings.",
			},
			"steps": {
				Type: genai.TypeArray,
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"step": {
							Type:        genai.TypeString,
							Description: "The exact Gherkin Then step text being evaluated.",
						},
						"status": {
							Type:        genai.TypeString,
							Format:      "enum",
							Enum:        []string{string(StepVerdictPass), string(StepVerdictFail), string(StepVerdictUnverifiable)},
							Description: "pass, fail, or unverifiable (for assertions outside browser observability such as server logs).",
						},
						"evidence": {
							Type:        genai.TypeString,
							Description: "Specific empirical evidence observed in the screenshot, AXT, URL, or action summary.",
						},
					},
					Required: []string{"step", "status", "evidence"},
				},
			},
		},
		Required: []string{"passed", "steps", "summary"},
	}
}

func buildVerificationPrompt(
	outcomes []gherkin.Step,
	axt string,
	finalURL string,
	actionSummary string,
	secrets *SecretStore,
) string {
	return buildVerificationPromptWithContext(outcomes, VerifyContext{
		FinalAXT:      axt,
		FinalURL:      finalURL,
		ActionSummary: actionSummary,
	}, nil, secrets)
}

func buildVerificationPromptWithContext(
	outcomes []gherkin.Step,
	vctx VerifyContext,
	keyframes []VerificationKeyframe,
	secrets *SecretStore,
) string {
	redact := func(s string) string {
		if secrets == nil {
			return s
		}
		return secrets.RedactString(s)
	}

	var b strings.Builder
	b.WriteString("# Layer 3 Verification Task\n\n")
	if len(keyframes) > 1 {
		fmt.Fprintf(&b, "Evaluate every expected Gherkin `Then` outcome below using the %d chronological keyframe screenshots attached in order (from initial baseline through state transitions to the final state), along with the AXT snapshots, action timeline, and CDP runtime invariants.\n", len(keyframes))
	} else {
		b.WriteString("Evaluate every expected Gherkin `Then` outcome below against the observed browser state, action timeline, and CDP runtime invariants.\n")
	}

	b.WriteString("\n## Expected Outcomes (Then)\n")
	for i, st := range outcomes {
		fmt.Fprintf(&b, "%d. %s\n", i+1, redact(formatStepLabel(st)))
		if len(st.DataTable) > 0 {
			for _, row := range st.DataTable {
				fmt.Fprintf(&b, "   | %s |\n", redact(strings.Join(row, " | ")))
			}
		}
		if st.DocString != nil && st.DocString.Content != "" {
			fmt.Fprintf(&b, "   ```%s\n   %s\n   ```\n", st.DocString.MediaType, redact(st.DocString.Content))
		}
	}

	b.WriteString("\n## Final Browser State\n")
	if u := strings.TrimSpace(redact(vctx.FinalURL)); u != "" {
		fmt.Fprintf(&b, "- Final URL: %s\n", u)
	} else {
		b.WriteString("- Final URL: (unavailable)\n")
	}

	if vctx.InvariantReport != nil {
		b.WriteString("\n## Browser Runtime Invariants (Layer 1 CDP Monitor)\n")
		if vctx.InvariantReport.Passed {
			fmt.Fprintf(&b, "- Status: PASSED (%d runtime checks run; 0 uncaught JS exceptions, 0 browser console errors, 0 secret leaks, 0 predicate violations).\n", vctx.InvariantReport.ChecksRun)
		} else {
			fmt.Fprintf(&b, "- Status: FAILED (%d runtime checks run; %d violation(s)):\n", vctx.InvariantReport.ChecksRun, len(vctx.InvariantReport.Violations))
			for _, v := range vctx.InvariantReport.Violations {
				fmt.Fprintf(&b, "  - [Turn %d] %s (%s): %s\n", v.Turn, v.Kind, redact(v.Name), redact(v.Message))
			}
		}
	}

	if summary := strings.TrimSpace(redact(vctx.ActionSummary)); summary != "" {
		b.WriteString("\n## Action Summary\n")
		b.WriteString(truncateText(summary, maxVerifySummary))
		b.WriteString("\n")
	}

	if len(keyframes) > 0 {
		b.WriteString("\n## Attached Visual Keyframes (Chronological Order)\n")
		for idx, kf := range keyframes {
			fmt.Fprintf(&b, "- Keyframe %d of %d — Turn %d: %s", idx+1, len(keyframes), kf.Turn, redact(kf.Label))
			if u := strings.TrimSpace(redact(kf.URL)); u != "" {
				fmt.Fprintf(&b, " (%s)", u)
			}
			b.WriteString("\n")
		}
		// Include non-final keyframe AXTs (compact budget) so early pre-condition
		// assertions can check semantic DOM presence/absence before mutations.
		for idx, kf := range keyframes {
			if idx == len(keyframes)-1 {
				continue
			}
			if cleanAXT := strings.TrimSpace(redact(kf.AXT)); cleanAXT != "" {
				fmt.Fprintf(&b, "\n### Keyframe %d Accessibility Tree (Turn %d — %s)\n", idx+1, kf.Turn, redact(kf.Label))
				b.WriteString(truncateText(cleanAXT, maxVerifyKeyframeAXT))
				b.WriteString("\n")
			}
		}
	}

	if cleanAXT := strings.TrimSpace(redact(vctx.FinalAXT)); cleanAXT != "" {
		b.WriteString("\n## Final Accessibility Tree (AXT)\n")
		b.WriteString(truncateText(cleanAXT, maxVerifyAXTChars))
		b.WriteString("\n")
	}

	b.WriteString("\nReturn a JSON object with fields: `passed` (boolean), `summary` (string), and `steps` (array of `{step, status, evidence}` where `status` is `\"pass\"`, `\"fail\"`, or `\"unverifiable\"`).\n")
	return b.String()
}

func extractVerificationResponseText(resp *genai.GenerateContentResponse) string {
	if resp == nil || len(resp.Candidates) == 0 || resp.Candidates[0] == nil || resp.Candidates[0].Content == nil {
		return ""
	}
	var parts []string
	for _, p := range resp.Candidates[0].Content.Parts {
		if p == nil || p.Thought || p.Text == "" {
			continue
		}
		parts = append(parts, p.Text)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// wireStepVerdict supports both the canonical {"step","status","evidence"} shape
// and the legacy ADR {"step","passed":bool,"evidence"} fallback shape.
type wireStepVerdict struct {
	Step     string `json:"step"`
	Status   string `json:"status"`
	Passed   *bool  `json:"passed"`
	Evidence string `json:"evidence"`
}

type wireVerificationReport struct {
	Passed  *bool             `json:"passed"`
	Summary string            `json:"summary"`
	Steps   []wireStepVerdict `json:"steps"`
}

// ParseVerificationJSON parses raw JSON (including markdown-fenced or prose-wrapped
// JSON) into a VerificationReport and enforces strict pass semantics:
//   - Passed is true iff zero reconciled steps have Status == StepVerdictFail
//     (and no expectedSteps were omitted by the model).
//   - HasUnverifiable is true iff at least one step has Status == StepVerdictUnverifiable.
//   - On completely malformed JSON that cannot be recovered, ParseVerificationJSON
//     returns a failed fallback VerificationReport (Passed=false, all expectedSteps
//     marked fail) alongside a non-nil error.
func ParseVerificationJSON(raw string, expectedSteps []gherkin.Step) (*VerificationReport, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return buildMalformedFallbackReport(raw, expectedSteps, "empty verification response"), fmt.Errorf("parse verification JSON: empty response")
	}

	wire, err := decodeVerificationPayload(trimmed)
	if err != nil {
		return buildMalformedFallbackReport(raw, expectedSteps, err.Error()), fmt.Errorf("parse verification JSON: %w", err)
	}

	parsed := make([]StepVerdict, 0, len(wire.Steps))
	for _, ws := range wire.Steps {
		status, note := normalizeStepStatus(ws.Status, ws.Passed)
		evidence := strings.TrimSpace(ws.Evidence)
		if note != "" {
			if evidence != "" {
				evidence = evidence + " (" + note + ")"
			} else {
				evidence = note
			}
		}
		parsed = append(parsed, StepVerdict{
			Step:     strings.TrimSpace(ws.Step),
			Status:   status,
			Evidence: evidence,
		})
	}

	reconciled := reconcileStepVerdicts(parsed, expectedSteps)

	failCount := 0
	unverifiableCount := 0
	for _, sv := range reconciled {
		switch sv.Status {
		case StepVerdictFail:
			failCount++
		case StepVerdictUnverifiable:
			unverifiableCount++
		}
	}

	passed := failCount == 0
	if len(reconciled) == 0 && len(expectedSteps) == 0 && wire.Passed != nil {
		passed = *wire.Passed
	}

	summary := strings.TrimSpace(wire.Summary)
	if summary == "" {
		summary = defaultVerificationSummary(reconciled, failCount, unverifiableCount)
	}

	return &VerificationReport{
		Passed:          passed,
		HasUnverifiable: unverifiableCount > 0,
		Steps:           reconciled,
		Summary:         summary,
		RawResponse:     raw,
	}, nil
}

func decodeVerificationPayload(trimmed string) (*wireVerificationReport, error) {
	candidates := []string{trimmed}
	if unfenced := stripMarkdownCodeFence(trimmed); unfenced != "" && unfenced != trimmed {
		candidates = append(candidates, unfenced)
	}
	if extracted := extractFirstJSONObject(trimmed); extracted != "" {
		candidates = append(candidates, extracted)
	}

	var lastErr error
	for _, cand := range candidates {
		var w wireVerificationReport
		if err := json.Unmarshal([]byte(cand), &w); err == nil {
			// Guard against unmarshaling an empty/unrelated JSON object like "{}"
			// when none of the expected fields exist.
			if w.Passed != nil || w.Steps != nil || w.Summary != "" {
				return &w, nil
			}
			lastErr = fmt.Errorf("JSON object missing verification fields (passed/steps/summary)")
			continue
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no valid JSON object found")
	}
	return nil, lastErr
}

func stripMarkdownCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return ""
	}
	// Drop opening fence line (e.g. ```json or ```)
	nl := strings.IndexByte(s, '\n')
	if nl < 0 {
		return ""
	}
	body := s[nl+1:]
	if idx := strings.LastIndex(body, "```"); idx >= 0 {
		body = body[:idx]
	}
	return strings.TrimSpace(body)
}

// extractFirstJSONObject extracts the first balanced {...} JSON object from s,
// ignoring braces inside JSON string literals.
func extractFirstJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return strings.TrimSpace(s[start : i+1])
			}
		}
	}
	return ""
}

func normalizeStepStatus(rawStatus string, passedFallback *bool) (StepVerdictStatus, string) {
	s := strings.ToLower(strings.TrimSpace(rawStatus))
	switch s {
	case "pass", "passed":
		return StepVerdictPass, ""
	case "fail", "failed":
		return StepVerdictFail, ""
	case "unverifiable", "inconclusive", "not_observable", "not observable", "unobservable":
		return StepVerdictUnverifiable, ""
	case "":
		if passedFallback != nil {
			if *passedFallback {
				return StepVerdictPass, ""
			}
			return StepVerdictFail, ""
		}
		return StepVerdictFail, "missing step status in verification response"
	default:
		return StepVerdictFail, fmt.Sprintf("unrecognized step status %q", rawStatus)
	}
}

func reconcileStepVerdicts(parsed []StepVerdict, expectedSteps []gherkin.Step) []StepVerdict {
	if len(expectedSteps) == 0 {
		return parsed
	}

	used := make([]bool, len(parsed))
	reconciled := make([]StepVerdict, len(expectedSteps))
	matched := make([]bool, len(expectedSteps))

	// First pass: match by normalized step text (with or without keyword prefix).
	for i, exp := range expectedSteps {
		expLabel := formatStepLabel(exp)
		expNormFull := normalizeStepKey(expLabel)
		expNormText := normalizeStepKey(exp.Text)

		for j, pv := range parsed {
			if used[j] {
				continue
			}
			pvNorm := normalizeStepKey(pv.Step)
			pvNoKw := normalizeStepKey(stripLeadingGherkinKeyword(pv.Step))
			if pvNorm == expNormFull || pvNorm == expNormText || (pvNoKw != "" && pvNoKw == expNormText) {
				used[j] = true
				matched[i] = true
				if pv.Step == "" {
					pv.Step = expLabel
				}
				reconciled[i] = pv
				break
			}
		}
	}

	// Second pass: positional match if exact count matches and remaining unmatched steps align 1-to-1.
	if len(parsed) == len(expectedSteps) {
		for i, exp := range expectedSteps {
			if matched[i] {
				continue
			}
			if !used[i] {
				used[i] = true
				matched[i] = true
				pv := parsed[i]
				if pv.Step == "" {
					pv.Step = formatStepLabel(exp)
				}
				reconciled[i] = pv
			}
		}
	}

	// Third pass: any expected step still missing is marked fail so omissions never pass silently.
	for i, exp := range expectedSteps {
		if matched[i] {
			continue
		}
		reconciled[i] = StepVerdict{
			Step:     formatStepLabel(exp),
			Status:   StepVerdictFail,
			Evidence: "step omitted from verification response",
		}
	}

	return reconciled
}

func buildMalformedFallbackReport(raw string, expectedSteps []gherkin.Step, reason string) *VerificationReport {
	steps := make([]StepVerdict, 0, len(expectedSteps))
	for _, exp := range expectedSteps {
		steps = append(steps, StepVerdict{
			Step:     formatStepLabel(exp),
			Status:   StepVerdictFail,
			Evidence: fmt.Sprintf("verification response could not be parsed as JSON: %s", reason),
		})
	}
	return &VerificationReport{
		Passed:          false,
		HasUnverifiable: false,
		Steps:           steps,
		Summary:         fmt.Sprintf("Verification failed: malformed JSON response (%s)", reason),
		RawResponse:     raw,
	}
}

func defaultVerificationSummary(steps []StepVerdict, failCount, unverifiableCount int) string {
	passCount := len(steps) - failCount - unverifiableCount
	if failCount > 0 {
		return fmt.Sprintf("Verification failed: %d passed, %d failed, %d unverifiable.", passCount, failCount, unverifiableCount)
	}
	if unverifiableCount > 0 {
		return fmt.Sprintf("Verification passed with unverifiable assertions: %d passed, %d unverifiable.", passCount, unverifiableCount)
	}
	return fmt.Sprintf("Verification passed: %d/%d Then step(s) verified.", passCount, len(steps))
}

func formatStepLabel(st gherkin.Step) string {
	kw := strings.TrimSpace(st.Keyword)
	if kw == "" {
		kw = string(st.Kind)
	}
	text := strings.TrimSpace(st.Text)
	if kw == "" {
		return text
	}
	if text == "" {
		return kw
	}
	return kw + " " + text
}

func normalizeStepKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

func stripLeadingGherkinKeyword(s string) string {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) < 2 {
		return s
	}
	switch strings.ToLower(fields[0]) {
	case "given", "when", "then", "and", "but", "*":
		return strings.Join(fields[1:], " ")
	default:
		return s
	}
}

func redactVerificationReport(r *VerificationReport, secrets *SecretStore) {
	if r == nil || secrets == nil {
		return
	}
	r.Summary = secrets.RedactString(r.Summary)
	r.RawResponse = secrets.RedactString(r.RawResponse)
	for i := range r.Steps {
		r.Steps[i].Step = secrets.RedactString(r.Steps[i].Step)
		r.Steps[i].Evidence = secrets.RedactString(r.Steps[i].Evidence)
	}
}
