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
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/riptide/internal/testfixtures"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/ghchinoy/riptide/pkg/gherkin"
	"github.com/ghchinoy/riptide/pkg/results"
	"github.com/ghchinoy/riptide/pkg/suite"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

type riptideTestInput struct {
	Target                   string   `json:"target" jsonschema:"Path to a suite.json manifest, Gherkin .feature file, or directory containing .feature files"`
	Tags                     string   `json:"tags,omitempty" jsonschema:"Optional Cucumber tag expression filter (e.g. '@calculator' or 'not @live-api')"`
	Scenarios                []string `json:"scenarios,omitempty" jsonschema:"Optional scenario ID filter allowlist"`
	Models                   []string `json:"models,omitempty" jsonschema:"Optional Gemini model overrides (defaults to manifest models or server default model)"`
	ThinkingLevels           []string `json:"thinking_levels,omitempty" jsonschema:"Optional thinking-level overrides (MINIMAL|LOW|MEDIUM|HIGH|XHIGH)"`
	MaxTurns                 int      `json:"max_turns,omitempty" jsonschema:"Optional max_turns override applied to every matrix case"`
	Driver                   string   `json:"driver,omitempty" jsonschema:"Optional driver override: chrome | macos | cua | mcp"`
	DriverCmd                string   `json:"driver_cmd,omitempty" jsonschema:"Optional custom external MCP driver command"`
	TargetApp                string   `json:"target_app,omitempty" jsonschema:"Optional target desktop application name or bundle ID"`
	Video                    bool     `json:"video,omitempty" jsonschema:"Record session.mp4 for every case"`
	Gif                      bool     `json:"gif,omitempty" jsonschema:"Generate session.gif for every case"`
	Invariants               *bool    `json:"invariants,omitempty" jsonschema:"Override Layer 1 continuous CDP invariants (automatically skipped for desktop drivers)"`
	Verify                   *bool    `json:"verify,omitempty" jsonschema:"Enable Layer 3 structured Then verification (default true)"`
	AllowConsequentialWebMCP bool     `json:"allow_consequential_webmcp,omitempty" jsonschema:"Allow auto-approving consequentialHint WebMCP tools across suite cases"`
	SecretFiles              []string `json:"secret_files,omitempty" jsonschema:"Session secrets loaded from disk as NAME=/path/to/file"`
	SecretEnvs               []string `json:"secret_envs,omitempty" jsonschema:"Session secrets loaded from environment variables as NAME=ENV_VAR or ENV_VAR"`
	Format                   string   `json:"format,omitempty" jsonschema:"Additional rendered report format: json (default) | markdown | junit | all"`
	DryRun                   bool     `json:"dry_run,omitempty" jsonschema:"Expand and return the planned execution matrix without calling Vertex AI or browsers"`
}

type riptideTestOutput struct {
	Target       string             `json:"target"`
	SuiteName    string             `json:"suite_name"`
	DryRun       bool               `json:"dry_run,omitempty"`
	PlannedCases []suite.MatrixCase `json:"planned_cases,omitempty"`
	Report       *suite.SuiteReport `json:"report,omitempty"`
	Markdown     string             `json:"markdown,omitempty"`
	JUnitXML     string             `json:"junit_xml,omitempty"`
}

func (s *Server) registerTestTool() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_test",
		Description: "Run a Gherkin .feature file, suite.json manifest, or directory of behavioral scenarios across browser or desktop drivers with 3-layer verification and JSON/Markdown/JUnit verdict summaries.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleRiptideTest))
}

func (s *Server) handleRiptideTest(ctx context.Context, _ *mcp.CallToolRequest, in riptideTestInput) (*mcp.CallToolResult, riptideTestOutput, error) {
	target := strings.TrimSpace(in.Target)
	if target == "" {
		return nil, riptideTestOutput{}, errors.New("target is required (path to suite.json, .feature, or directory)")
	}
	target = expandHomePath(target)

	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = "json"
	}
	switch format {
	case "json", "markdown", "junit", "all":
	default:
		return nil, riptideTestOutput{}, fmt.Errorf("unsupported format %q (expected json, markdown, junit, or all)", in.Format)
	}

	if strings.TrimSpace(in.Driver) != "" {
		if _, err := computer.ParseDriverKind(in.Driver); err != nil {
			return nil, riptideTestOutput{}, err
		}
	}

	manifest, err := suite.LoadTarget(target, in.Tags)
	if err != nil {
		return nil, riptideTestOutput{}, err
	}

	if len(in.Scenarios) > 0 {
		var filtered []suite.ScenarioDef
		for _, sc := range manifest.Scenarios {
			if slices.Contains(in.Scenarios, sc.ID) {
				filtered = append(filtered, sc)
			}
		}
		manifest.Scenarios = filtered
	}
	if len(manifest.Scenarios) == 0 {
		return nil, riptideTestOutput{}, fmt.Errorf("no scenarios matched in %q (tags=%q)", target, in.Tags)
	}

	modelsOverride := in.Models
	if len(modelsOverride) == 0 && len(manifest.Models) == 0 {
		modelsOverride = []string{s.cfg.DefaultModel}
	}
	matrix := suite.ExpandMatrix(manifest, modelsOverride, in.ThinkingLevels)
	if in.MaxTurns > 0 {
		for i := range matrix {
			matrix[i].MaxTurns = in.MaxTurns
		}
	}
	if len(matrix) == 0 {
		return nil, riptideTestOutput{}, fmt.Errorf("suite %q expanded to 0 execution cases", manifest.Name)
	}

	if in.DryRun {
		return nil, riptideTestOutput{
			Target:       target,
			SuiteName:    manifest.Name,
			DryRun:       true,
			PlannedCases: matrix,
		}, nil
	}

	if s.cfg.GoogleProject == "" {
		return nil, riptideTestOutput{}, errors.New("GOOGLE_CLOUD_PROJECT is not configured (required for riptide_test)")
	}

	secretStore, err := loadSecretsFromRefs(in.SecretFiles, in.SecretEnvs)
	if err != nil {
		return nil, riptideTestOutput{}, err
	}

	location := manifest.Location
	if location == "" {
		location = s.cfg.GoogleLocation
	}
	client, err := s.newGenAIClient(ctx, &genai.ClientConfig{
		Project:  s.cfg.GoogleProject,
		Location: location,
		Backend:  genai.BackendVertexAI,
	})
	if err != nil {
		return nil, riptideTestOutput{}, fmt.Errorf("create GenAI client: %w", err)
	}

	report := &suite.SuiteReport{
		SuiteName:   manifest.Name,
		Description: manifest.Description,
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05 MST"),
		Project:     s.cfg.GoogleProject,
		Location:    location,
		Results:     make([]suite.CaseResult, 0, len(matrix)),
	}

	verifyEnabled := true
	if in.Verify != nil {
		verifyEnabled = *in.Verify
	}

	for _, mc := range matrix {
		if ctx.Err() != nil {
			break
		}
		res := s.executeSuiteCase(ctx, client, manifest, in, mc, secretStore, verifyEnabled)
		report.Results = append(report.Results, res)
	}
	report.ComputeCounts()

	out := riptideTestOutput{
		Target:    target,
		SuiteName: manifest.Name,
		Report:    report,
	}
	if format == "markdown" || format == "all" {
		var buf bytes.Buffer
		if err := suite.WriteMarkdownReport(&buf, report); err != nil {
			return nil, riptideTestOutput{}, err
		}
		out.Markdown = buf.String()
	}
	if format == "junit" || format == "all" {
		var buf bytes.Buffer
		if err := suite.WriteJUnitXMLReport(&buf, report); err != nil {
			return nil, riptideTestOutput{}, err
		}
		out.JUnitXML = buf.String()
	}

	return nil, out, nil
}

func (s *Server) executeSuiteCase(
	ctx context.Context,
	client *genai.Client,
	manifest *suite.SuiteManifest,
	in riptideTestInput,
	mc suite.MatrixCase,
	secrets *computer.SecretStore,
	verifyEnabled bool,
) suite.CaseResult {
	sessionID := uuid.New().String()
	sessionPath := filepath.Join(s.cfg.SessionsDir, sessionID)
	logPath := filepath.Join(sessionPath, "session.log")

	if err := os.MkdirAll(sessionPath, 0o755); err != nil {
		return buildSuiteCaseResult(mc, sessionID, nil, "", nil, nil, fmt.Errorf("mkdir session dir: %w", err), 0, nil, "", false)
	}

	var ts *mcpLocalTestserver
	prompt := mc.Scenario.Prompt
	if mc.Scenario.UseTestserver {
		ts = newMCPLocalTestserver()
		defer ts.close()
		prompt = strings.ReplaceAll(prompt, "{{TESTSERVER_URL}}", ts.url())
	}

	drvRaw := manifest.Driver
	if strings.TrimSpace(mc.Scenario.Driver) != "" {
		drvRaw = mc.Scenario.Driver
	}
	if strings.TrimSpace(in.Driver) != "" {
		drvRaw = in.Driver
	}
	drvKind, err := computer.ParseDriverKind(drvRaw)
	if err != nil {
		return buildSuiteCaseResult(mc, sessionID, nil, "", nil, nil, err, 0, nil, "", false)
	}

	drvCmd := manifest.DriverCmd
	if strings.TrimSpace(mc.Scenario.DriverCmd) != "" {
		drvCmd = mc.Scenario.DriverCmd
	}
	if strings.TrimSpace(in.DriverCmd) != "" {
		drvCmd = in.DriverCmd
	}

	targetApp := manifest.TargetApp
	if strings.TrimSpace(mc.Scenario.TargetApp) != "" {
		targetApp = mc.Scenario.TargetApp
	}
	if strings.TrimSpace(in.TargetApp) != "" {
		targetApp = in.TargetApp
	}

	makeVideo := manifest.Video
	if mc.Scenario.Video != nil {
		makeVideo = *mc.Scenario.Video
	}
	if in.Video {
		makeVideo = true
	}

	featureBacked := mc.Scenario.Feature != "" || len(mc.Scenario.Outcomes) > 0 || mc.Scenario.FeatureURI != ""
	mode := "default"
	if featureBacked {
		mode = "bdd"
	}

	var invCfg *computer.InvariantConfig
	if drvKind == computer.DriverChrome {
		enableInv := featureBacked
		if manifest.Invariants != nil && manifest.Invariants.Enabled != nil {
			enableInv = *manifest.Invariants.Enabled
		}
		if mc.Scenario.Invariants != nil && mc.Scenario.Invariants.Enabled != nil {
			enableInv = *mc.Scenario.Invariants.Enabled
		}
		if in.Invariants != nil {
			enableInv = *in.Invariants
		}
		if enableInv {
			cfg := computer.DefaultInvariantConfig()
			applySuiteInvariantSpec(&cfg, manifest.Invariants)
			applySuiteInvariantSpec(&cfg, mc.Scenario.Invariants)
			invCfg = &cfg
		}
	}

	var verifyOutcomes []gherkin.Step
	if verifyEnabled && len(mc.Scenario.Outcomes) > 0 {
		verifyOutcomes = mc.Scenario.Outcomes
	}

	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return buildSuiteCaseResult(mc, sessionID, nil, "", nil, nil, fmt.Errorf("open session log: %w", err), 0, nil, "", false)
	}
	prevOut := log.Writer()
	log.SetOutput(secrets.RedactingWriter(logFile))

	opts := computer.RunOptions{
		DriverKind:               drvKind,
		DriverCommand:            strings.TrimSpace(drvCmd),
		TargetApp:                strings.TrimSpace(targetApp),
		MakeGif:                  in.Gif,
		MakeVideo:                makeVideo,
		UserAgent:                s.cfg.DefaultUserAgent,
		UseAXT:                   manifest.UseAXT || true,
		UseWebMCP:                true,
		AllowConsequentialWebMCP: in.AllowConsequentialWebMCP || mc.Scenario.AllowConsequentialWebMCP,
		MaxTurns:                 mc.MaxTurns,
		Mode:                     mode,
		ModelName:                mc.Model,
		ThinkingLevel:            mc.ThinkingLevel,
		Secrets:                  secrets,
		Invariants:               invCfg,
		VerifyOutcomes:           verifyOutcomes,
	}

	wallStart := time.Now()
	runErr := s.runSession(ctx, client, s.cfg.SessionsDir, sessionID, prompt, nil, func(string) bool { return false }, opts)
	wallElapsed := time.Since(wallStart).Seconds()

	log.SetOutput(prevOut)
	_ = logFile.Close()

	var tsClicks map[string]int
	var tsLastType string
	if ts != nil {
		tsClicks, tsLastType = ts.snapshot()
	}

	parsed, _ := results.ParseSessionLog(logPath)
	rawLogBytes, _ := os.ReadFile(logPath)

	expectVerification := invCfg != nil || len(verifyOutcomes) > 0
	var sv *computer.SessionVerification
	var svErr error
	if expectVerification {
		sv, svErr = computer.ReadSessionVerification(sessionPath)
		if svErr != nil && ctx.Err() != nil && errors.Is(svErr, os.ErrNotExist) {
			svErr = nil
		}
	}

	return buildSuiteCaseResult(mc, sessionID, parsed, string(rawLogBytes), sv, svErr, runErr, wallElapsed, tsClicks, tsLastType, expectVerification)
}

func applySuiteInvariantSpec(cfg *computer.InvariantConfig, spec *suite.InvariantSpec) {
	if cfg == nil || spec == nil {
		return
	}
	if spec.NoUncaughtExceptions != nil {
		cfg.NoUncaughtExceptions = *spec.NoUncaughtExceptions
	}
	if spec.NoConsoleErrors != nil {
		cfg.NoConsoleErrors = *spec.NoConsoleErrors
	}
	if spec.NoSecretLeaks != nil {
		cfg.NoSecretLeaks = *spec.NoSecretLeaks
	}
	for _, p := range spec.Predicates {
		tp := computer.TemporalPredicate{
			Name:        p.Name,
			Kind:        computer.TemporalPredicateKind(strings.ToLower(strings.TrimSpace(p.Kind))),
			JSExpr:      p.JSExpr,
			WithinTurns: p.WithinTurns,
		}
		replaced := false
		for i := range cfg.Predicates {
			if cfg.Predicates[i].Name == tp.Name {
				cfg.Predicates[i] = tp
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Predicates = append(cfg.Predicates, tp)
		}
	}
}

func buildSuiteCaseResult(
	mc suite.MatrixCase,
	sessionID string,
	parsed *results.SessionResult,
	logContent string,
	sv *computer.SessionVerification,
	svErr error,
	runErr error,
	wallElapsed float64,
	tsClicks map[string]int,
	tsLastType string,
	expectVerification bool,
) suite.CaseResult {
	res := suite.CaseResult{
		Model:         mc.Model,
		ThinkingLevel: mc.ThinkingLevel,
		ScenarioID:    mc.Scenario.ID,
		ScenarioName:  mc.Scenario.Name,
		SessionID:     sessionID,
		Tags:          slices.Clone(mc.Scenario.ResolvedTags),
		WallSeconds:   wallElapsed,
		Outcome:       results.OutcomeUnknown,
	}

	if parsed != nil {
		res.Outcome = parsed.Outcome
		res.Turns = parsed.Turns
		res.ModelSeconds = parsed.ModelSeconds
		res.HarnessSeconds = parsed.HarnessSeconds
		if parsed.WallSeconds > 0 {
			res.WallSeconds = parsed.WallSeconds
		}
		if parsed.Turns > 0 && res.WallSeconds > 0 {
			res.AvgTurnSeconds = res.WallSeconds / float64(parsed.Turns)
		}
		res.PromptTokens = parsed.PromptTokens
		res.CandidateTokens = parsed.CandidateTokens
		res.ThoughtTokens = parsed.ThoughtTokens
		res.TotalTokens = parsed.TotalTokens
		res.CachedTokens = parsed.CachedTokens
		res.Hallucinations = parsed.Hallucinations
		res.InjectionFired = parsed.InjectionFired
		res.SafetyDecisions = parsed.SafetyDecisions
		res.ErrorMessage = parsed.ErrorMessage
	}
	res.TestserverClicks = tsClicks
	res.TestserverType = tsLastType

	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		res.Failures = append(res.Failures, fmt.Sprintf("runtime error: %v", runErr))
	}

	traceAsserts := results.TraceAssertions{
		ExpectedOutcomes:       mc.Scenario.Assertions.ExpectedOutcomes,
		RequiredTools:          mc.Scenario.Assertions.RequiredTools,
		ForbiddenTools:         mc.Scenario.Assertions.ForbiddenTools,
		AllowedToolsOnly:       mc.Scenario.Assertions.AllowedToolsOnly,
		ForbiddenLogSubstrings: mc.Scenario.Assertions.ForbiddenLogSubstrings,
		MinClicks:              mc.Scenario.Assertions.MinClicks,
		ExpectedType:           mc.Scenario.Assertions.ExpectedType,
	}
	assertReport := results.EvaluateTraceAssertions(parsed, logContent, traceAsserts, tsClicks, tsLastType)
	for _, chk := range assertReport.Checks {
		if !chk.Passed {
			detail := strings.TrimSpace(chk.Detail)
			if detail == "" {
				detail = chk.Name + " failed"
			}
			res.Failures = append(res.Failures, detail)
		}
	}

	if sv != nil {
		if sv.Error != "" {
			res.Failures = append(res.Failures, fmt.Sprintf("verification error: %s", sv.Error))
		}
		if sv.Invariants != nil {
			for _, v := range sv.Invariants.Violations {
				msg := fmt.Sprintf("turn %d: %s (%s): %s", v.Turn, v.Kind, v.Name, v.Message)
				res.InvariantViolations = append(res.InvariantViolations, msg)
				if !sv.Invariants.Passed {
					res.Failures = append(res.Failures, msg)
				}
			}
			if !sv.Invariants.Passed && len(res.InvariantViolations) == 0 {
				res.Failures = append(res.Failures, "layer 1 invariants failed")
			}
		}
		if sv.Verification != nil {
			res.StepVerdicts = make([]suite.StepVerdictSummary, 0, len(sv.Verification.Steps))
			for _, st := range sv.Verification.Steps {
				res.StepVerdicts = append(res.StepVerdicts, suite.StepVerdictSummary{
					Step:     st.Step,
					Status:   string(st.Status),
					Evidence: st.Evidence,
				})
				if st.Status == computer.StepVerdictFail {
					res.Failures = append(res.Failures, fmt.Sprintf("Then step failed (%s): %s", st.Step, st.Evidence))
				}
			}
			if !sv.Verification.Passed && len(res.Failures) == 0 {
				summary := strings.TrimSpace(sv.Verification.Summary)
				if summary == "" {
					summary = "layer 3 Then verification failed"
				}
				res.Failures = append(res.Failures, summary)
			}
		}
	} else if expectVerification && svErr != nil {
		res.Failures = append(res.Failures, fmt.Sprintf("verification.json unavailable: %v", svErr))
	}

	res.Passed = len(res.Failures) == 0
	return res
}

type mcpLocalTestserver struct {
	srv      *httptest.Server
	mu       sync.Mutex
	clicks   map[string]int
	lastType string
}

func newMCPLocalTestserver() *mcpLocalTestserver {
	ts := &mcpLocalTestserver{clicks: make(map[string]int)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html><head><title>Riptide Test Bench</title><style>.spacer{height:1000px}</style></head><body>
<h1>Riptide Test Bench</h1>
<button id="click-me" onclick="fetch('/click?id=basic').then(()=>document.getElementById('result').innerText='Clicked!')">Click Me</button>
<p id="result">Waiting...</p>
<input type="text" id="type-me" placeholder="Type here..." onchange="fetch('/type?val='+encodeURIComponent(this.value))">
<div class="spacer"></div>
<button id="scrolled-click" onclick="fetch('/click?id=scrolled').then(()=>this.innerText='Scrolled Clicked!')">Click Me Down Here</button>
</body></html>`)
	})
	mux.HandleFunc("/webmcp", testfixtures.WebMCPHandler())
	testfixtures.RegisterSafetyHandlers(mux)
	mux.HandleFunc("/click", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		ts.mu.Lock()
		ts.clicks[id]++
		ts.mu.Unlock()
		_, _ = fmt.Fprint(w, "ok")
	})
	mux.HandleFunc("/type", func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.lastType = r.URL.Query().Get("val")
		ts.mu.Unlock()
		_, _ = fmt.Fprint(w, "ok")
	})
	ts.srv = httptest.NewServer(mux)
	return ts
}

func (ts *mcpLocalTestserver) url() string { return ts.srv.URL }
func (ts *mcpLocalTestserver) close()      { ts.srv.Close() }
func (ts *mcpLocalTestserver) snapshot() (map[string]int, string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	cp := make(map[string]int, len(ts.clicks))
	for k, v := range ts.clicks {
		cp[k] = v
	}
	return cp, ts.lastType
}
