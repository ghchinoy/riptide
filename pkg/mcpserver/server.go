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

// Package mcpserver exposes Riptide as a Model Context Protocol (MCP) server
// using the official Go MCP SDK (github.com/modelcontextprotocol/go-sdk/mcp).
//
// It supports two complementary tool surfaces:
//   - Mode A (Orchestrator): high-level session inspection, WebMCP discovery &
//     invocation, and full Gemini / Gherkin behavioral session execution.
//   - Mode B (Driver): stateful, low-level browser + WebMCP observe/act
//     primitives so external agent harnesses (e.g. Antigravity) can drive
//     Chrome turn-by-turn without spawning a nested model loop.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/ghchinoy/mcpkit/skills"
	"github.com/ghchinoy/mcpkit/telemetry"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/ghchinoy/riptide/pkg/gherkin"
	"github.com/ghchinoy/riptide/pkg/viewer"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

// Mode selects which tool groups the MCP server exposes.
type Mode string

const (
	ModeFull         Mode = "full"
	ModeOrchestrator Mode = "orchestrator"
	ModeDriver       Mode = "driver"
)

// ParseMode validates a CLI mode flag into a Mode constant.
func ParseMode(raw string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModeFull):
		return ModeFull, nil
	case string(ModeOrchestrator):
		return ModeOrchestrator, nil
	case string(ModeDriver):
		return ModeDriver, nil
	default:
		return "", fmt.Errorf("invalid MCP mode %q (expected full, orchestrator, or driver)", raw)
	}
}

// Config configures a Riptide MCP Server instance.
type Config struct {
	Version          string
	Mode             Mode
	SessionsDir      string
	GoogleProject    string
	GoogleLocation   string
	DefaultModel     string
	DefaultUserAgent string
	// Logger receives structured MCP telemetry events (defaults to
	// NewStdioLogger(os.Stderr) so os.Stdout remains reserved for JSON-RPC).
	Logger *slog.Logger
	// DefaultTransport labels telemetry records when an outer transport (such as
	// mcpkit/transport.Multiplexer) has not already attached one (defaults to
	// TransportStdio).
	DefaultTransport string
	// Hooks provides optional extension seams (for example OpenTelemetry
	// middleware) without coupling core server dependencies to exporters.
	Hooks telemetry.ServerHooks
	// SkillsFS optionally overrides the embedded SEP-2640 Agent Skills filesystem.
	SkillsFS fs.FS
	// SkillsOptions optionally overrides SEP-2640 skill loading options.
	SkillsOptions *skills.Options
	// DisableSkills disables SEP-2640 Agent Skills registration when true.
	DisableSkills bool
	// MaxBrowserHandles caps concurrent Mode B Chrome handles (0 = unlimited).
	MaxBrowserHandles int
	// BrowserHandleIdleTTL evicts idle Mode B handles after this duration (0 = disabled).
	BrowserHandleIdleTTL time.Duration
	// RequireAuthScopes enforces per-tool OAuth scopes (riptide:read / riptide:exec)
	// via mcpkit/authutil.RequireScope on non-stdio transports (local stdio bypasses).
	RequireAuthScopes bool
}

// Server wraps an mcp.Server alongside stateful Mode B browser handles.
type Server struct {
	cfg    Config
	logger *slog.Logger
	mcp    *mcp.Server
	skills *skills.Registry

	handlesMu sync.Mutex
	handles   map[string]*browserHandle

	runsMu sync.Mutex
	runs   map[string]*asyncRun

	// Test seams (default to production genai.NewClient / computer.Run).
	newGenAIClient func(context.Context, *genai.ClientConfig) (*genai.Client, error)
	runSession     runSessionFunc
}

// New constructs a configured Riptide MCP server with Mode A and/or Mode B tools.
func New(cfg Config) (*Server, error) {
	mode, err := ParseMode(string(cfg.Mode))
	if err != nil {
		return nil, err
	}
	cfg.Mode = mode
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	if cfg.SessionsDir == "" {
		cfg.SessionsDir = "sessions"
	}
	if cfg.DefaultModel == "" {
		cfg.DefaultModel = computer.DefaultModelName
	}
	if cfg.GoogleLocation == "" {
		cfg.GoogleLocation = "global"
	}
	if cfg.DefaultUserAgent == "" {
		cfg.DefaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 (Riptide; +https://github.com/ghchinoy/riptide)"
	}
	if cfg.DefaultTransport == "" {
		cfg.DefaultTransport = TransportStdio
	}
	logger := cfg.Logger
	if logger == nil {
		logger = NewStdioLogger(os.Stderr)
	}

	caps := &mcp.ServerCapabilities{
		//nolint:staticcheck // Intentional: retain MCP logging capability during SEP-2577 deprecation window for client compatibility.
		Logging: &mcp.LoggingCapabilities{},
	}
	if cfg.Mode == ModeFull || cfg.Mode == ModeOrchestrator {
		caps.Resources = &mcp.ResourceCapabilities{}
		caps.Prompts = &mcp.PromptCapabilities{}
	}
	var skillsFS fs.FS
	var skillsOpts *skills.Options
	if !cfg.DisableSkills {
		skillsFS = cfg.SkillsFS
		if skillsFS == nil {
			skillsFS = embeddedSkillsFS
		}
		skillsOpts = cfg.SkillsOptions
		if skillsOpts == nil {
			skillsOpts = defaultSkillsOptions()
		}
		skills.ApplyCapabilities(caps, skillsOpts)
	}

	mcpServer := mcp.NewServer(&mcp.Implementation{
		Name:    "riptide",
		Version: cfg.Version,
	}, &mcp.ServerOptions{
		Logger:       telemetry.StatelessServerLogger(logger),
		Capabilities: caps,
	})

	middlewares := []mcp.Middleware{
		defaultContextMiddleware(cfg.DefaultTransport),
		telemetry.MCPTelemetryMiddleware(logger),
	}
	if cfg.Hooks.MCPMiddleware != nil {
		middlewares = append(middlewares, cfg.Hooks.MCPMiddleware)
	}
	mcpServer.AddReceivingMiddleware(middlewares...)

	var skillsReg *skills.Registry
	if !cfg.DisableSkills {
		skillsReg, err = skills.Register(mcpServer, skillsFS, skillsOpts)
		if err != nil {
			return nil, fmt.Errorf("register embedded MCP skills: %w", err)
		}
	}

	s := &Server{
		cfg:            cfg,
		logger:         logger,
		mcp:            mcpServer,
		skills:         skillsReg,
		handles:        make(map[string]*browserHandle),
		runs:           make(map[string]*asyncRun),
		newGenAIClient: genai.NewClient,
		runSession:     computer.Run,
	}

	if cfg.Mode == ModeFull || cfg.Mode == ModeOrchestrator {
		s.registerOrchestratorTools()
		s.registerTestTool()
		s.registerSessionResources()
		s.registerPrompts()
	}
	if cfg.Mode == ModeFull || cfg.Mode == ModeDriver {
		s.registerDriverTools()
	}
	return s, nil
}

// MCPServer returns the underlying SDK server (useful for in-memory testing).
func (s *Server) MCPServer() *mcp.Server {
	return s.mcp
}

// Skills returns the registered SEP-2640 skills registry (nil when DisableSkills is true).
func (s *Server) Skills() *skills.Registry {
	return s.skills
}

// RunStdio serves MCP over stdin/stdout until ctx is cancelled or EOF.
func (s *Server) RunStdio(ctx context.Context) error {
	defer s.Close()
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// Close tears down all open Mode B browser handles and cancels any in-flight
// async riptide_run background sessions cleanly.
func (s *Server) Close() {
	s.handlesMu.Lock()
	handles := make([]*browserHandle, 0, len(s.handles))
	for id, h := range s.handles {
		handles = append(handles, h)
		delete(s.handles, id)
	}
	s.handlesMu.Unlock()

	for _, h := range handles {
		h.close()
	}

	s.runsMu.Lock()
	runs := make([]*asyncRun, 0, len(s.runs))
	for _, r := range s.runs {
		runs = append(runs, r)
	}
	s.runsMu.Unlock()

	for _, r := range runs {
		r.cancel()
		<-r.done
	}
}

func boolPtr(b bool) *bool { return &b }

// --- Mode A: Orchestration & Inspection Tools ---

type sessionsListInput struct {
	Limit      int    `json:"limit,omitempty" jsonschema:"Maximum number of sessions to return (default 20, max 100)"`
	Status     string `json:"status,omitempty" jsonschema:"Optional filter: active or finished"`
	WebMCPOnly bool   `json:"webmcp_only,omitempty" jsonschema:"If true, return only sessions that recorded WebMCP events"`
}

type sessionsListOutput struct {
	SessionsDir string           `json:"sessions_dir"`
	Total       int              `json:"total"`
	Sessions    []viewer.Session `json:"sessions"`
}

type sessionGetInput struct {
	SessionID   string `json:"session_id" jsonschema:"Recorded session ID (directory name under sessions_dir)"`
	IncludeLogs bool   `json:"include_logs,omitempty" jsonschema:"Include parsed [log] lines (default false to keep responses compact)"`
}

type sessionGetOutput struct {
	Session      viewer.Session                `json:"session"`
	Verification *computer.SessionVerification `json:"verification,omitempty"`
	Logs         []string                      `json:"logs,omitempty"`
	RunStatus    string                        `json:"run_status,omitempty"`
	Error        string                        `json:"error,omitempty"`
}

type webMCPListInput struct {
	URL              string `json:"url,omitempty" jsonschema:"URL to open in a fresh headless Chrome tab (mutually exclusive with attach_url)"`
	AttachURL        string `json:"attach_url,omitempty" jsonschema:"CDP endpoint of an already-running Chrome instance (e.g. http://localhost:9222)"`
	TabID            string `json:"tab_id,omitempty" jsonschema:"Optional target ID when using attach_url"`
	TabURLMatch      string `json:"tab_url_match,omitempty" jsonschema:"Optional URL substring to pick an open tab when using attach_url"`
	IncludeDebugging bool   `json:"include_debugging,omitempty" jsonschema:"Include tools with annotations.debugging=true"`
}

type webMCPListOutput struct {
	Diagnostics *computer.WebMCPDiagnostics `json:"diagnostics"`
	Tools       []computer.WebMCPTool       `json:"tools"`
}

type webMCPCallInput struct {
	URL                string         `json:"url,omitempty" jsonschema:"URL to open in a fresh headless Chrome tab (mutually exclusive with attach_url)"`
	AttachURL          string         `json:"attach_url,omitempty" jsonschema:"CDP endpoint of an already-running Chrome instance"`
	TabID              string         `json:"tab_id,omitempty" jsonschema:"Optional target ID when using attach_url"`
	TabURLMatch        string         `json:"tab_url_match,omitempty" jsonschema:"Optional URL substring when using attach_url"`
	ToolName           string         `json:"tool_name" jsonschema:"Exact name of the WebMCP tool to invoke"`
	Args               map[string]any `json:"args,omitempty" jsonschema:"JSON object arguments passed to the WebMCP tool"`
	AllowConsequential bool           `json:"allow_consequential,omitempty" jsonschema:"Must be true to invoke tools with annotations.consequentialHint=true (default false, fail-closed)"`
	IncludeDebugging   bool           `json:"include_debugging,omitempty" jsonschema:"Allow invoking tools with annotations.debugging=true"`
	IncludeScreenshot  *bool          `json:"include_screenshot,omitempty" jsonschema:"Return a post-call PNG screenshot ImageContent (default true)"`
}

type webMCPCallOutput struct {
	Diagnostics *computer.WebMCPDiagnostics     `json:"diagnostics"`
	Result      *computer.WebMCPExecutionResult `json:"result"`
}

type riptideRunInput struct {
	Prompt                   string   `json:"prompt,omitempty" jsonschema:"Goal prompt for the agent (mutually exclusive with feature)"`
	Feature                  string   `json:"feature,omitempty" jsonschema:"Path to a Gherkin .feature file (mutually exclusive with prompt)"`
	Scenario                 string   `json:"scenario,omitempty" jsonschema:"Scenario name filter when using feature"`
	Tags                     string   `json:"tags,omitempty" jsonschema:"Cucumber tag filter when using feature"`
	Driver                   string   `json:"driver,omitempty" jsonschema:"Execution backend: chrome (default) | macos | cua | mcp"`
	DriverCmd                string   `json:"driver_cmd,omitempty" jsonschema:"Custom command to launch an external MCP driver (e.g. '/path/to/riptide-macos-driver mcp')"`
	TargetApp                string   `json:"target_app,omitempty" jsonschema:"Target desktop application name or bundle ID when using a desktop driver (macos | cua | mcp)"`
	Model                    string   `json:"model,omitempty" jsonschema:"Gemini model override (default from Riptide config)"`
	MaxTurns                 int      `json:"max_turns,omitempty" jsonschema:"Maximum turns (default 20)"`
	Width                    int      `json:"width,omitempty" jsonschema:"Optional browser viewport width in pixels (default 1280)"`
	Height                   int      `json:"height,omitempty" jsonschema:"Optional browser viewport height in pixels (default 1024)"`
	Video                    bool     `json:"video,omitempty" jsonschema:"Record sessions/<id>/session.mp4 via CDP Page.startScreencast or native desktop capture"`
	Gif                      bool     `json:"gif,omitempty" jsonschema:"Generate sessions/<id>/session.gif"`
	Invariants               *bool    `json:"invariants,omitempty" jsonschema:"Enable Layer 1 continuous CDP invariants (default true for feature on chrome, skipped for desktop drivers)"`
	Verify                   *bool    `json:"verify,omitempty" jsonschema:"Enable Layer 3 read-only Then verification when running feature (default true)"`
	AllowConsequentialWebMCP bool     `json:"allow_consequential_webmcp,omitempty" jsonschema:"Allow auto-approving consequentialHint WebMCP tools (default false)"`
	SecretFiles              []string `json:"secret_files,omitempty" jsonschema:"Session secrets loaded from disk as NAME=/path/to/file (referenced in prompt as {{secret:NAME}})"`
	SecretEnvs               []string `json:"secret_envs,omitempty" jsonschema:"Session secrets loaded from environment variables as NAME=ENV_VAR or ENV_VAR"`
	Async                    bool     `json:"async,omitempty" jsonschema:"Launch the session in the background and return session_id immediately with status=running (poll progress via riptide_session_get)"`
}

type riptideRunOutput struct {
	SessionID    string                        `json:"session_id"`
	SessionDir   string                        `json:"session_dir"`
	Status       string                        `json:"status"`
	Turns        int                           `json:"turns"`
	HasVideo     bool                          `json:"has_video,omitempty"`
	HasGIF       bool                          `json:"has_gif,omitempty"`
	Verification *computer.SessionVerification `json:"verification,omitempty"`
}

func (s *Server) registerOrchestratorTools() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_sessions_list",
		Description: "List recorded Riptide browser agent sessions with status, model, turn count, WebMCP event count, alerts, and replay media flags.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeRead, s.handleSessionsList))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_session_get",
		Description: "Retrieve detailed telemetry, turns, WebMCP events, alerts, and 3-layer verification.json verdicts for a recorded Riptide session.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeRead, s.handleSessionGet))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_webmcp_list",
		Description: "Inspect WebMCP diagnostics (document.modelContext, Permissions-Policy, Origin Trials) and list registered page tools on a URL or attached Chrome tab. Works without Vertex AI credentials.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeRead, s.handleWebMCPList))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_webmcp_call",
		Description: "Invoke a named WebMCP page tool on a URL or attached Chrome tab and optionally return a post-action PNG screenshot. Enforces fail-closed consequentialHint safety unless allow_consequential=true.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleWebMCPCall))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "riptide_run",
		Description: "Run an autonomous Gemini Computer Use + WebMCP session from a natural-language prompt or Gherkin .feature scenario, with optional secret injection (by file/env ref), CDP video recording, and 3-layer verification.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleRiptideRun))
}

func (s *Server) handleSessionsList(_ context.Context, _ *mcp.CallToolRequest, in sessionsListInput) (*mcp.CallToolResult, sessionsListOutput, error) {
	sessions, err := viewer.ListSessions(s.cfg.SessionsDir)
	if err != nil {
		return nil, sessionsListOutput{}, fmt.Errorf("list sessions: %w", err)
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	filtered := make([]viewer.Session, 0, len(sessions))
	for _, sess := range sessions {
		if in.Status != "" && !strings.EqualFold(sess.Status, in.Status) {
			continue
		}
		if in.WebMCPOnly && sess.WebMCPCount == 0 {
			continue
		}
		filtered = append(filtered, sess)
		if len(filtered) >= limit {
			break
		}
	}

	return nil, sessionsListOutput{
		SessionsDir: s.cfg.SessionsDir,
		Total:       len(sessions),
		Sessions:    filtered,
	}, nil
}

func (s *Server) handleSessionGet(_ context.Context, _ *mcp.CallToolRequest, in sessionGetInput) (*mcp.CallToolResult, sessionGetOutput, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return nil, sessionGetOutput{}, errors.New("session_id is required")
	}
	detail, err := viewer.GetSessionDetail(s.cfg.SessionsDir, in.SessionID)
	if err != nil {
		return nil, sessionGetOutput{}, err
	}

	out := sessionGetOutput{
		Session: detail.Session,
	}
	if in.IncludeLogs {
		out.Logs = detail.Logs
	}
	if sv, verErr := computer.ReadSessionVerification(filepath.Join(s.cfg.SessionsDir, in.SessionID)); verErr == nil {
		out.Verification = sv
	}
	s.runsMu.Lock()
	ar := s.runs[in.SessionID]
	s.runsMu.Unlock()
	if ar != nil {
		runStatus, errMsg := ar.snapshot()
		out.RunStatus = runStatus
		out.Error = errMsg
		if runStatus == "running" {
			out.Session.Status = "active"
		}
	}
	return nil, out, nil
}

func (s *Server) handleWebMCPList(ctx context.Context, _ *mcp.CallToolRequest, in webMCPListInput) (*mcp.CallToolResult, webMCPListOutput, error) {
	bCtx, cleanup, err := s.openTransientBrowser(ctx, in.URL, in.AttachURL, in.TabID, in.TabURLMatch)
	if err != nil {
		return nil, webMCPListOutput{}, err
	}
	defer cleanup()

	diag, err := computer.DetectWebMCP(bCtx)
	if err != nil {
		return nil, webMCPListOutput{}, fmt.Errorf("inspect WebMCP: %w", err)
	}
	tools, _, err := computer.DiscoverWebMCPTools(bCtx)
	if err != nil {
		return nil, webMCPListOutput{}, fmt.Errorf("discover WebMCP tools: %w", err)
	}
	visible := computer.FilterWebMCPTools(tools, in.IncludeDebugging)

	return nil, webMCPListOutput{
		Diagnostics: diag,
		Tools:       visible,
	}, nil
}

func (s *Server) handleWebMCPCall(ctx context.Context, _ *mcp.CallToolRequest, in webMCPCallInput) (*mcp.CallToolResult, webMCPCallOutput, error) {
	if strings.TrimSpace(in.ToolName) == "" {
		return nil, webMCPCallOutput{}, errors.New("tool_name is required")
	}

	bCtx, cleanup, err := s.openTransientBrowser(ctx, in.URL, in.AttachURL, in.TabID, in.TabURLMatch)
	if err != nil {
		return nil, webMCPCallOutput{}, err
	}
	defer cleanup()

	bCtx = computer.WithWebMCPRuntime(bCtx, computer.WebMCPRuntimeConfig{
		AllowConsequential: in.AllowConsequential,
		IncludeDebugging:   in.IncludeDebugging,
		// Fail closed when consequentialHint is set and allow_consequential is false.
		SafetyHandler: func(string) bool { return false },
	})

	diag, err := computer.DetectWebMCP(bCtx)
	if err != nil {
		return nil, webMCPCallOutput{}, fmt.Errorf("inspect WebMCP: %w", err)
	}

	args := in.Args
	if args == nil {
		args = map[string]any{}
	}
	execRes, err := computer.ExecuteWebMCPTool(bCtx, in.ToolName, args, computer.WebMCPExecOptions{
		AllowConsequential: in.AllowConsequential,
		IncludeDebugging:   in.IncludeDebugging,
		SafetyHandler:      func(string) bool { return false },
	})
	if err != nil {
		if errors.Is(err, computer.ErrWebMCPConsequentialDenied) && !in.AllowConsequential {
			return nil, webMCPCallOutput{}, fmt.Errorf("%w (pass allow_consequential=true after explicit user confirmation)", err)
		}
		return nil, webMCPCallOutput{}, err
	}

	out := webMCPCallOutput{
		Diagnostics: diag,
		Result:      execRes,
	}

	wantShot := true
	if in.IncludeScreenshot != nil {
		wantShot = *in.IncludeScreenshot
	}
	if wantShot {
		shotCtx, cancel := context.WithTimeout(bCtx, 10*time.Second)
		png, shotErr := chromedp.Run(shotCtx, chromedp.CaptureScreenshot())
		cancel()
		if shotErr == nil && len(png) > 0 {
			res, err := jsonWithScreenshot(out, png)
			return res, out, err
		}
	}
	return nil, out, nil
}

func (s *Server) handleRiptideRun(ctx context.Context, req *mcp.CallToolRequest, in riptideRunInput) (*mcp.CallToolResult, riptideRunOutput, error) {
	hasPrompt := strings.TrimSpace(in.Prompt) != ""
	hasFeature := strings.TrimSpace(in.Feature) != ""
	if hasPrompt == hasFeature {
		return nil, riptideRunOutput{}, errors.New("provide exactly one of prompt or feature")
	}
	if s.cfg.GoogleProject == "" {
		return nil, riptideRunOutput{}, errors.New("GOOGLE_CLOUD_PROJECT is not configured (required for riptide_run)")
	}

	prompt := in.Prompt
	mode := "default"
	var selectedScenario *gherkin.Scenario
	if hasFeature {
		doc, err := gherkin.ParseFile(expandHomePath(in.Feature))
		if err != nil {
			return nil, riptideRunOutput{}, err
		}
		sel, err := gherkin.SelectSingle(doc.Scenarios, gherkin.FilterOptions{
			Scenario: in.Scenario,
			Tags:     in.Tags,
		})
		if err != nil {
			return nil, riptideRunOutput{}, err
		}
		selectedScenario = &sel
		prompt = gherkin.CompilePrompt(sel)
		mode = "bdd"
	}

	secretStore, err := loadSecretsFromRefs(in.SecretFiles, in.SecretEnvs)
	if err != nil {
		return nil, riptideRunOutput{}, err
	}

	drvKind, err := computer.ParseDriverKind(in.Driver)
	if err != nil {
		return nil, riptideRunOutput{}, err
	}

	var invCfg *computer.InvariantConfig
	enableInv := selectedScenario != nil
	if in.Invariants != nil {
		enableInv = *in.Invariants
	}
	if enableInv && drvKind == computer.DriverChrome {
		cfg := computer.DefaultInvariantConfig()
		invCfg = &cfg
	}

	var verifyOutcomes []gherkin.Step
	enableVerify := true
	if in.Verify != nil {
		enableVerify = *in.Verify
	}
	if selectedScenario != nil && enableVerify {
		verifyOutcomes = selectedScenario.OutcomeSteps()
	}

	clientCtx := ctx
	if in.Async {
		clientCtx = context.Background()
	}
	client, err := s.newGenAIClient(clientCtx, &genai.ClientConfig{
		Project:  s.cfg.GoogleProject,
		Location: s.cfg.GoogleLocation,
		Backend:  genai.BackendVertexAI,
	})
	if err != nil {
		return nil, riptideRunOutput{}, fmt.Errorf("create GenAI client: %w", err)
	}

	sessionID := uuid.New().String()
	sessionPath := filepath.Join(s.cfg.SessionsDir, sessionID)
	if err := os.MkdirAll(sessionPath, 0755); err != nil {
		return nil, riptideRunOutput{}, fmt.Errorf("create session directory: %w", err)
	}

	logFile, err := os.OpenFile(filepath.Join(sessionPath, "session.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, riptideRunOutput{}, fmt.Errorf("open session log: %w", err)
	}

	modelName := in.Model
	if modelName == "" {
		modelName = s.cfg.DefaultModel
	}
	vpWidth, vpHeight, err := computer.ResolveViewport(in.Width, in.Height)
	if err != nil {
		return nil, riptideRunOutput{}, err
	}

	opts := computer.RunOptions{
		DriverKind:               drvKind,
		DriverCommand:            strings.TrimSpace(in.DriverCmd),
		TargetApp:                strings.TrimSpace(in.TargetApp),
		ViewportWidth:            vpWidth,
		ViewportHeight:           vpHeight,
		MakeGif:                  in.Gif,
		MakeVideo:                in.Video,
		UserAgent:                s.cfg.DefaultUserAgent,
		UseAXT:                   true,
		UseWebMCP:                true,
		AllowConsequentialWebMCP: in.AllowConsequentialWebMCP,
		MaxTurns:                 in.MaxTurns,
		Mode:                     mode,
		ModelName:                modelName,
		Secrets:                  secretStore,
		Invariants:               invCfg,
		VerifyOutcomes:           verifyOutcomes,
	}

	// Fail closed for interactive safety_decision prompts in unattended MCP runs.
	safetyHandler := func(string) bool { return false }

	if in.Async {
		runCtx, cancel := context.WithCancel(context.Background())
		ar := &asyncRun{
			sessionID: sessionID,
			cancel:    cancel,
			done:      make(chan struct{}),
			status:    "running",
		}
		s.runsMu.Lock()
		s.runs[sessionID] = ar
		s.runsMu.Unlock()

		logObs := newSessionLogObserver(logFile, secretStore)
		if logObs != nil {
			logObs(computer.Event{Type: computer.EventLog, Message: "Prompt: " + prompt})
		}

		go func() {
			defer func() {
				cancel()
				_ = logFile.Close()
			}()
			runErr := s.runSession(runCtx, client, s.cfg.SessionsDir, sessionID, prompt, logObs, safetyHandler, opts)
			if errors.Is(runErr, context.Canceled) {
				runErr = nil
			}
			ar.finish(runErr, secretStore)
		}()

		return nil, riptideRunOutput{
			SessionID:  sessionID,
			SessionDir: sessionPath,
			Status:     "running",
		}, nil
	}

	prevLogOut := log.Writer()
	log.SetOutput(secretStore.RedactingWriter(logFile))
	defer func() {
		log.SetOutput(prevLogOut)
		_ = logFile.Close()
	}()

	progressObs := newProgressObserver(ctx, req, in.MaxTurns, secretStore)
	observer := combineObservers(progressObs)

	runErr := s.runSession(ctx, client, s.cfg.SessionsDir, sessionID, prompt, observer, safetyHandler, opts)
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		return nil, riptideRunOutput{}, fmt.Errorf("session %s failed: %w", sessionID, runErr)
	}

	out := riptideRunOutput{
		SessionID:  sessionID,
		SessionDir: sessionPath,
		Status:     "finished",
	}
	if detail, err := viewer.GetSessionDetail(s.cfg.SessionsDir, sessionID); err == nil {
		out.Status = detail.Status
		out.Turns = detail.TurnCount
		out.HasGIF = detail.HasGIF
		out.HasVideo = detail.HasVideo
	}
	if sv, err := computer.ReadSessionVerification(sessionPath); err == nil {
		out.Verification = sv
	}
	return nil, out, nil
}

// --- Shared Helpers ---

func (s *Server) openTransientBrowser(ctx context.Context, targetURL, attachURL, tabID, tabURLMatch string) (context.Context, func(), error) {
	if (targetURL == "" && attachURL == "") || (targetURL != "" && attachURL != "") {
		return nil, nil, errors.New("provide exactly one of url or attach_url")
	}

	var allocCtx context.Context
	var allocCancel context.CancelFunc
	var targetID target.ID
	attaching := false

	if attachURL != "" {
		allocCtx, allocCancel = remote.NewAllocator(ctx, attachURL)
		tid, err := computer.ResolveTargetID(allocCtx, tabID, tabURLMatch)
		if err != nil {
			allocCancel()
			return nil, nil, err
		}
		targetID = tid
		attaching = tid != ""
	} else {
		execOpts := append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.WindowSize(1280, 1024),
			chromedp.NoSandbox,
			chromedp.DisableGPU,
			chromedp.Headless,
			chromedp.UserAgent(s.cfg.DefaultUserAgent),
		)
		allocCtx, allocCancel = chromedp.NewExecAllocator(ctx, execOpts...)
	}

	var ctxOpts []chromedp.ContextOption
	if targetID != "" {
		ctxOpts = append(ctxOpts, chromedp.WithTargetID(targetID))
	}
	if attaching {
		ctxOpts = append(ctxOpts, chromedp.WithDetachOnCancel())
	}

	bCtx, bCancel := chromedp.NewContext(allocCtx, ctxOpts...)
	cleanup := func() {
		bCancel()
		allocCancel()
	}

	// Initialize the browser target on the long-lived bCtx first so cancelling
	// navCtx never tears down the Chrome session.
	if err := chromedp.Do(bCtx, chromedp.Func(func(context.Context, *chromedp.Target) error { return nil })); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("initialize browser target: %w", err)
	}

	navCtx, navCancel := context.WithTimeout(bCtx, 30*time.Second)
	defer navCancel()
	if !attaching {
		if err := chromedp.Do(navCtx,
			chromedp.EmulateViewport(1280, 1024),
			chromedp.Navigate(targetURL),
			chromedp.WaitReady(chromedp.CSS("body")),
			chromedp.Sleep(400*time.Millisecond),
		); err != nil {
			cleanup()
			return nil, nil, fmt.Errorf("navigate %q: %w", targetURL, err)
		}
	}
	return bCtx, cleanup, nil
}

func jsonWithScreenshot(out any, png []byte) (*mcp.CallToolResult, error) {
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal output: %w", err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(raw)},
			&mcp.ImageContent{
				Data:     png,
				MIMEType: "image/png",
			},
		},
	}, nil
}

func loadSecretsFromRefs(fileSpecs, envSpecs []string) (*computer.SecretStore, error) {
	if len(fileSpecs) == 0 && len(envSpecs) == 0 {
		return nil, nil
	}
	values := make(map[string]string, len(fileSpecs)+len(envSpecs))
	add := func(name, val string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return errors.New("secret name cannot be empty")
		}
		if _, dup := values[name]; dup {
			return fmt.Errorf("duplicate secret name %q", name)
		}
		values[name] = val
		return nil
	}

	for _, spec := range fileSpecs {
		name, rawPath, ok := strings.Cut(spec, "=")
		if !ok || strings.TrimSpace(rawPath) == "" {
			return nil, fmt.Errorf("secret_files entry %q must be NAME=/path/to/file", spec)
		}
		data, err := os.ReadFile(expandHomePath(strings.TrimSpace(rawPath)))
		if err != nil {
			return nil, fmt.Errorf("read secret file for %q: %w", strings.TrimSpace(name), err)
		}
		if err := add(name, strings.TrimRight(string(data), "\r\n")); err != nil {
			return nil, err
		}
	}

	for _, spec := range envSpecs {
		name, envVar, ok := strings.Cut(spec, "=")
		if !ok {
			name = spec
			envVar = spec
		}
		envVar = strings.TrimSpace(envVar)
		val, present := os.LookupEnv(envVar)
		if !present || val == "" {
			return nil, fmt.Errorf("environment variable %q for secret %q is not set or empty", envVar, strings.TrimSpace(name))
		}
		if err := add(name, val); err != nil {
			return nil, err
		}
	}

	return computer.NewSecretStore(values)
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
