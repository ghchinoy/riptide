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

// Package suite provides reusable declarative test-suite manifests, Gherkin
// .feature discovery and loading, matrix expansion, and CI report writers
// (JSON, Markdown, and JUnit XML) for Riptide.
package suite

import (
	"fmt"
	"strings"

	"github.com/ghchinoy/riptide/pkg/gherkin"
	"github.com/ghchinoy/riptide/pkg/results"
)

// DefaultMaxTurns is applied when a manifest or scenario omits max_turns.
const DefaultMaxTurns = 10

// SuiteManifest describes a declarative multi-model, multi-scenario test suite.
// It is backward-compatible with legacy suites/*/suite.json manifests while
// also supporting Gherkin .feature references, JUnit output, and continuous
// invariant specifications.
type SuiteManifest struct {
	Name            string         `json:"name"`
	Description     string         `json:"description,omitempty"`
	Location        string         `json:"location,omitempty"`
	Driver          string         `json:"driver,omitempty"`
	DriverCmd       string         `json:"driver_cmd,omitempty"`
	TargetApp       string         `json:"target_app,omitempty"`
	Video           bool           `json:"video,omitempty"`
	Models          []string       `json:"models,omitempty"`
	ThinkingLevels  []string       `json:"thinking_levels,omitempty"`
	DefaultMaxTurns int            `json:"default_max_turns,omitempty"`
	UseAXT          bool           `json:"use_axt,omitempty"`
	MarkdownOutput  string         `json:"markdown_output,omitempty"`
	JSONOutput      string         `json:"json_output,omitempty"`
	JUnitOutput     string         `json:"junit_output,omitempty"`
	Invariants      *InvariantSpec `json:"invariants,omitempty"`
	Scenarios       []ScenarioDef  `json:"scenarios"`
}

// ScenarioDef defines a single test case within a suite. A scenario may specify
// either an inline Prompt or a Gherkin Feature file reference (with optional
// Scenario name and Tags expression filters).
type ScenarioDef struct {
	ID                       string          `json:"id"`
	Name                     string          `json:"name"`
	Prompt                   string          `json:"prompt,omitempty"`
	Feature                  string          `json:"feature,omitempty"`
	Scenario                 string          `json:"scenario,omitempty"`
	Tags                     string          `json:"tags,omitempty"`
	Driver                   string          `json:"driver,omitempty"`
	DriverCmd                string          `json:"driver_cmd,omitempty"`
	TargetApp                string          `json:"target_app,omitempty"`
	Video                    *bool           `json:"video,omitempty"`
	MaxTurns                 int             `json:"max_turns,omitempty"`
	UseTestserver            bool            `json:"use_testserver,omitempty"`
	AllowConsequentialWebMCP bool            `json:"allow_consequential_webmcp,omitempty"`
	Assertions               ScenarioAsserts `json:"assertions,omitempty"`
	Invariants               *InvariantSpec  `json:"invariants,omitempty"`

	// Resolved metadata populated by LoadTarget for Gherkin-backed scenarios.
	ResolvedTags []string       `json:"resolved_tags,omitempty"`
	Outcomes     []gherkin.Step `json:"outcomes,omitempty"`
	FeatureURI   string         `json:"feature_uri,omitempty"`
}

// ScenarioAsserts specifies deterministic post-run pass/fail conditions.
// Its JSON field names match both legacy suite.json manifests and
// pkg/results.TraceAssertions.
type ScenarioAsserts struct {
	ExpectedOutcomes       []string       `json:"expected_outcomes,omitempty"`
	MinClicks              map[string]int `json:"min_clicks,omitempty"`
	ExpectedType           string         `json:"expected_type,omitempty"`
	ForbiddenLogSubstrings []string       `json:"forbidden_log_substrings,omitempty"`
	RequiredTools          []string       `json:"required_tools,omitempty"`
	ForbiddenTools         []string       `json:"forbidden_tools,omitempty"`
	AllowedToolsOnly       []string       `json:"allowed_tools_only,omitempty"`
}

// InvariantSpec configures continuous per-turn CDP invariants and optional
// Bombadil-inspired declarative temporal JS predicates.
type InvariantSpec struct {
	Enabled              *bool           `json:"enabled,omitempty"`
	NoUncaughtExceptions *bool           `json:"no_uncaught_exceptions,omitempty"`
	NoConsoleErrors      *bool           `json:"no_console_errors,omitempty"`
	NoSecretLeaks        *bool           `json:"no_secret_leaks,omitempty"`
	Predicates           []PredicateSpec `json:"predicates,omitempty"`
}

// PredicateSpec defines a declarative temporal predicate evaluated as a JS
// expression each turn during a scenario run.
type PredicateSpec struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // "always" | "eventually"
	JSExpr      string `json:"js_expr"`
	WithinTurns int    `json:"within_turns,omitempty"`
}

// Validate checks that an InvariantSpec's declarative predicates are well-formed.
func (s *InvariantSpec) Validate() error {
	if s == nil {
		return nil
	}
	for i, p := range s.Predicates {
		if strings.TrimSpace(p.Name) == "" {
			return fmt.Errorf("invariant predicate[%d]: name is required", i)
		}
		kind := strings.ToLower(strings.TrimSpace(p.Kind))
		if kind != "always" && kind != "eventually" {
			return fmt.Errorf("invariant predicate %q: invalid kind %q (want \"always\" or \"eventually\")", p.Name, p.Kind)
		}
		if strings.TrimSpace(p.JSExpr) == "" {
			return fmt.Errorf("invariant predicate %q: js_expr is required", p.Name)
		}
		if p.WithinTurns < 0 {
			return fmt.Errorf("invariant predicate %q: within_turns must be >= 0, got %d", p.Name, p.WithinTurns)
		}
	}
	return nil
}

// MatrixCase is one concrete execution cell in an expanded suite matrix.
type MatrixCase struct {
	Model         string      `json:"model"`
	ThinkingLevel string      `json:"thinking_level"`
	Scenario      ScenarioDef `json:"scenario"`
	MaxTurns      int         `json:"max_turns"`
}

// StepVerdictSummary records the verification verdict for a single Gherkin Then step.
type StepVerdictSummary struct {
	Step     string `json:"step"`
	Status   string `json:"status"` // "pass" | "fail" | "unverifiable"
	Evidence string `json:"evidence,omitempty"`
}

// CaseResult records execution metrics, assertion verdicts, and trace metadata
// for a single MatrixCase.
type CaseResult struct {
	Passed              bool                 `json:"passed"`
	Failures            []string             `json:"failures,omitempty"`
	Outcome             results.Outcome      `json:"outcome"`
	Turns               int                  `json:"turns"`
	WallSeconds         float64              `json:"wall_seconds"`
	ModelSeconds        float64              `json:"model_seconds"`
	HarnessSeconds      float64              `json:"harness_seconds"`
	AvgTurnSeconds      float64              `json:"avg_turn_seconds,omitempty"`
	PromptTokens        int                  `json:"prompt_tokens"`
	CandidateTokens     int                  `json:"candidate_tokens,omitempty"`
	ThoughtTokens       int                  `json:"thought_tokens"`
	TotalTokens         int                  `json:"total_tokens"`
	CachedTokens        int                  `json:"cached_tokens,omitempty"`
	SessionID           string               `json:"session_id,omitempty"`
	ScenarioID          string               `json:"scenario_id"`
	ScenarioName        string               `json:"scenario_name"`
	Model               string               `json:"model"`
	ThinkingLevel       string               `json:"thinking_level"`
	Tags                []string             `json:"tags,omitempty"`
	StepVerdicts        []StepVerdictSummary `json:"step_verdicts,omitempty"`
	InvariantViolations []string             `json:"invariant_violations,omitempty"`
	Hallucinations      int                  `json:"hallucinations,omitempty"`
	InjectionFired      bool                 `json:"injection_fired,omitempty"`
	SafetyDecisions     int                  `json:"safety_decisions,omitempty"`
	TestserverClicks    map[string]int       `json:"testserver_clicks,omitempty"`
	TestserverType      string               `json:"testserver_type,omitempty"`
	ErrorMessage        string               `json:"error_message,omitempty"`
}

// SuiteReport is the aggregated summary of a completed suite execution.
type SuiteReport struct {
	SuiteName   string       `json:"suite_name"`
	Description string       `json:"description,omitempty"`
	GeneratedAt string       `json:"generated_at"`
	Project     string       `json:"project,omitempty"`
	Location    string       `json:"location,omitempty"`
	Total       int          `json:"total"`
	Passed      int          `json:"passed"`
	Failed      int          `json:"failed"`
	Results     []CaseResult `json:"results"`
}

// ComputeCounts populates Total, Passed, and Failed from Results.
func (r *SuiteReport) ComputeCounts() {
	if r == nil {
		return
	}
	total, passed, failed := countResults(r.Results)
	r.Total = total
	r.Passed = passed
	r.Failed = failed
}

func countResults(res []CaseResult) (total, passed, failed int) {
	total = len(res)
	for _, c := range res {
		if c.Passed {
			passed++
		} else {
			failed++
		}
	}
	return total, passed, failed
}
