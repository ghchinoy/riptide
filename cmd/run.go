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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/ghchinoy/riptide/pkg/gherkin"
	"github.com/ghchinoy/riptide/pkg/tui"
	"github.com/ghchinoy/riptide/pkg/viewer"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"google.golang.org/genai"
)

var runCmd = &cobra.Command{
	GroupID: "agent",
	Use:     "run",
	Short:   "Run an agent session against a URL or current browser state",
	Long: `Run starts a Gemini 3.5 Flash agent harness session.

The agent captures a screenshot, sends it to Gemini with your prompt, and
executes the returned actions (clicks, typing, scrolling) in a headless Chrome
browser. It loops until the goal is achieved, the turn limit is reached, or
you press Ctrl+C.

Credentials are loaded from (in priority order):
  1. GOOGLE_CLOUD_PROJECT / GOOGLE_CLOUD_LOCATION env vars
  2. ~/.config/riptide/config.yaml  (run 'riptide config init' to create)
  3. Local .env file`,
	Example: `  # Basic session with TUI
  riptide run --prompt "Go to google.com and search for 'Gemini 3.5'"

  # Headless / agent-friendly mode
  RIPTIDE_NO_TUI=1 riptide run --prompt "..." --max-turns 20

  # Visual audit mode
  riptide run --prompt "Check the homepage" --mode audit

  # Show the browser window for debugging
  riptide run --prompt "..." --show-browser

  # Serve the session viewer alongside the run
  riptide run --prompt "..." --serve

  # Override the model for this run only
  riptide run --prompt "..." --model gemini-helium

  # Inject a secret from a file without sending it to Vertex AI or logging it
  riptide run --secret-file API_KEY=~/keys/api.txt --prompt "Enter {{secret:API_KEY}} and click Save"

  # Execute a single Gherkin (.feature) behavioral scenario
  riptide run --feature tests/login.feature

  # Select a specific scenario from a multi-scenario .feature file by name or tag
  riptide run --feature tests/webmcp-studio.feature --tags "@offline-capable"
  riptide run --feature tests/webmcp-studio.feature --scenario "Full WebMCP tool matrix"`,
	RunE: runSession,
}

func init() {
	f := runCmd.Flags()

	f.StringP("prompt", "p", "", "The task for the agent to complete (mutually exclusive with --feature)")
	f.String("feature", "", "Path to a Gherkin .feature file to execute a single scenario from (mutually exclusive with --prompt)")
	f.String("scenario", "", "Scenario name filter when using --feature (case-insensitive match)")
	f.String("tags", "", "Cucumber tag expression filter when using --feature (e.g. '@offline-capable', 'not @live-api')")
	f.Int("max-turns", 0, "Maximum interaction turns (0 = use config/default)")
	f.Int("max-screenshots", 0, "Screenshots to keep in context (0 = use config/default)")
	f.Bool("gif", false, "Generate a session.gif replay")
	f.Bool("video", false, "Record a continuous session.mp4 video (CDP screencast or native desktop capture)")
	f.Bool("show-browser", false, "Show the Chrome window (disable headless)")
	f.Bool("axt", false, "Inject Accessibility Tree alongside screenshots")
	f.Bool("webmcp", true, "Enable automatic WebMCP tool discovery and execution (session.webmcp)")
	f.Bool("allow-consequential-webmcp", false, "Auto-approve WebMCP tools with annotations.consequentialHint (default: require confirmation)")
	f.Bool("webmcp-include-debugging", false, "Expose WebMCP tools with annotations.debugging to the model")
	f.String("mode", "", "Operation mode: default | audit | bdd")
	f.Bool("tui", false, "Use the interactive TUI (overrides tui.enabled config)")
	f.Bool("quit-on-exit", false, "Auto-exit TUI when session finishes")
	f.Bool("high-contrast", false, "High-contrast TUI theme")
	f.String("user-agent", "", "Custom browser User-Agent string")
	f.Bool("transparent-ua", false, "Append Riptide identifier to User-Agent")
	f.Bool("serve", false, "Start session viewer alongside the agent")
	// hyt.1: full-page debug screenshots default OFF (expensive resize-capture-resize cycle).
	f.Bool("debug-screenshots", false, "Save full-page turn_N_full.png screenshots (slow on tall SPAs, useful for debugging)")
	f.String("model", "", "Gemini model to use for computer use (empty = use config/model.name, default: "+computer.DefaultModelName+")")
	f.Int("thinking-budget", 0, "Token budget for internal reasoning (0 = use config/model.thinking_budget)")
	f.String("thinking-level", "", "Thinking level for internal reasoning (MINIMAL | LOW | MEDIUM | HIGH | XHIGH)")
	f.String("attach", "", "CDP endpoint of an already-running Chrome instance to attach to (e.g. http://localhost:9222)")
	f.String("tab-id", "", "Target ID of a specific open tab to attach to (requires --attach)")
	f.String("tab-url-match", "", "Substring match to pick an open tab by URL (requires --attach)")
	f.Int("width", 0, fmt.Sprintf("Browser viewport width in pixels (0 = config/default %d)", computer.DefaultViewportWidth))
	f.Int("height", 0, fmt.Sprintf("Browser viewport height in pixels (0 = config/default %d)", computer.DefaultViewportHeight))
	f.String("driver", "", "Execution backend: chrome (default) | cua | macos | mcp")
	f.String("driver-cmd", "", "Custom command to launch an external MCP driver (e.g. '/path/to/riptide-macos-driver mcp')")
	f.String("target-app", "", "Target desktop app name or bundle ID when using a desktop driver (cua | macos | mcp)")
	f.StringArray("secret", nil, "Session secret as NAME=VALUE (reference in prompt as {{secret:NAME}}; repeatable)")
	f.StringArray("secret-file", nil, "Load session secret from file as NAME=/path/to/file (reference as {{secret:NAME}}; repeatable)")
	f.StringArray("secret-env", nil, "Load session secret from env var as NAME=ENV_VAR or ENV_VAR (reference as {{secret:NAME}}; repeatable)")
	f.StringArray("block-domain", nil, "Block navigation to matching domain or wildcard subdomain (e.g. evil.example.com, *.ads.example.com; repeatable)")
	f.Bool("invariants", false, "Enable Layer 1 continuous CDP invariants (default: true with --feature, false with --prompt)")
	f.Bool("verify", true, "Enable Layer 3 read-only Then step verification when running --feature (ignored if no Then steps)")
}

func runSession(cmd *cobra.Command, _ []string) error {
	// Resolve prompt / Gherkin feature input early so flag errors fail fast locally.
	flags := cmd.Flags()
	rawPrompt, _ := flags.GetString("prompt")
	featurePath, _ := flags.GetString("feature")
	scenarioFilter, _ := flags.GetString("scenario")
	tagExpr, _ := flags.GetString("tags")

	resolveString := func(flag, key string) string {
		if flags.Changed(flag) {
			v, _ := flags.GetString(flag)
			return v
		}
		if key != "" && viper.IsSet(key) {
			return viper.GetString(key)
		}
		return ""
	}

	mode := resolveString("mode", "session.mode")
	prompt, mode, selectedScenario, err := resolveRunPromptAndMode(
		rawPrompt, featurePath, scenarioFilter, tagExpr, mode, flags.Changed("mode"),
	)
	if err != nil {
		return err
	}

	// Validate credentials before doing any heavy work.
	project := viper.GetString("google.project")
	location := viper.GetString("google.location")
	if project == "" || location == "" {
		credentialsHint()
		return fmt.Errorf("missing credentials")
	}

	// Resolve remaining settings: flag > viper (env/file/default).
	resolveBool := func(flag, key string) bool {
		if flags.Changed(flag) {
			v, _ := flags.GetBool(flag)
			return v
		}
		return viper.GetBool(key)
	}
	resolveInt := func(flag, key string) int {
		if flags.Changed(flag) {
			v, _ := flags.GetInt(flag)
			return v
		}
		return viper.GetInt(key)
	}

	maxTurns := resolveInt("max-turns", "session.max_turns")
	maxScreenshots := resolveInt("max-screenshots", "session.max_screenshots")
	makeGif := resolveBool("gif", "session.gif")
	makeVideo := resolveBool("video", "session.video")
	showBrowser := resolveBool("show-browser", "session.show_browser")
	useAXT := resolveBool("axt", "session.axt")
	useWebMCP := resolveBool("webmcp", "session.webmcp")
	allowConsequentialWebMCP := resolveBool("allow-consequential-webmcp", "session.allow_consequential_webmcp")
	webMCPIncludeDebugging := resolveBool("webmcp-include-debugging", "session.webmcp_include_debugging")
	useTUI := resolveBool("tui", "tui.enabled")
	quitOnExit := resolveBool("quit-on-exit", "tui.quit_on_exit")
	highContrast := resolveBool("high-contrast", "tui.high_contrast")
	serve := resolveBool("serve", "")
	debugScreenshots := resolveBool("debug-screenshots", "session.debug_screenshots")
	sessionsDir := viper.GetString("sessions.dir")
	modelName := resolveString("model", "model.name")
	if modelName == "" {
		modelName = computer.DefaultModelName
	}
	thinkingBudget := int32(resolveInt("thinking-budget", "model.thinking_budget"))
	thinkingLevel := resolveString("thinking-level", "model.thinking_level")
	attachURL := resolveString("attach", "browser.attach_url")
	tabID := resolveString("tab-id", "browser.tab_id")
	tabURLMatch := resolveString("tab-url-match", "browser.tab_url_match")
	vpWidth, vpHeight, err := computer.ResolveViewport(
		resolveInt("width", "browser.width"),
		resolveInt("height", "browser.height"),
	)
	if err != nil {
		return err
	}
	driverKindRaw := resolveString("driver", "driver.kind")
	driverKind, err := computer.ParseDriverKind(driverKindRaw)
	if err != nil {
		return err
	}
	driverCmd := resolveString("driver-cmd", "driver.command")
	targetApp := resolveString("target-app", "driver.target_app")

	secretSpecs, _ := flags.GetStringArray("secret")
	secretFileSpecs, _ := flags.GetStringArray("secret-file")
	secretEnvSpecs, _ := flags.GetStringArray("secret-env")
	secretStore, err := loadSessionSecrets(secretSpecs, secretFileSpecs, secretEnvSpecs)
	if err != nil {
		return fmt.Errorf("invalid session secret configuration: %w", err)
	}
	cliBlockedDomains, _ := flags.GetStringArray("block-domain")
	blockedDomains := append([]string{}, viper.GetStringSlice("session.block_domains")...)
	blockedDomains = append(blockedDomains, cliBlockedDomains...)
	if _, err := computer.NewDomainBlocklist(blockedDomains); err != nil {
		return err
	}

	if flags.Changed("thinking-budget") && flags.Changed("thinking-level") {
		return fmt.Errorf("cannot specify both --thinking-budget and --thinking-level; choose one")
	}
	// Avoid sending both config-file thinking_budget and thinking_level together.
	if flags.Changed("thinking-budget") {
		thinkingLevel = ""
	} else if thinkingLevel != "" {
		thinkingBudget = 0
	}
	if tabID != "" && tabURLMatch != "" {
		return fmt.Errorf("cannot specify both --tab-id and --tab-url-match; choose one")
	}
	if attachURL == "" && (tabID != "" || tabURLMatch != "") {
		return fmt.Errorf("--tab-id and --tab-url-match require --attach <cdp-url>")
	}
	if attachURL != "" && flags.Changed("show-browser") {
		fmt.Fprintf(os.Stderr, "%s --show-browser is ignored when attaching to an existing browser via --attach\n", styleWarn.Render("Warning:"))
	}

	warnIfLegacyComputerUseModel(modelName)

	// Respect RIPTIDE_NO_TUI and --json for AX/headless mode.
	useJSON, _ := cmd.Root().PersistentFlags().GetBool("json")
	if os.Getenv("RIPTIDE_NO_TUI") != "" || useJSON {
		useTUI = false
	}

	invariantsFlag, _ := flags.GetBool("invariants")
	verifyFlag, _ := flags.GetBool("verify")
	invCfg, verifyOutcomes := resolveVerificationOptions(
		selectedScenario,
		invariantsFlag, flags.Changed("invariants"),
		verifyFlag,
	)

	// Build User-Agent.
	ua := viper.GetString("session.user_agent")
	if flags.Changed("user-agent") {
		ua, _ = flags.GetString("user-agent")
	}
	transparentUA := resolveBool("transparent-ua", "session.transparent_ua")
	if transparentUA {
		ua = ua + " (Riptide; +https://github.com/ghchinoy/riptide)"
	}

	// Start optional session viewer (loopback-only by default).
	if serve {
		addr := fmt.Sprintf("127.0.0.1:%d", viper.GetInt("viewer.port"))
		go func() {
			if err := viewer.StartWithConfig(viewer.Config{
				Addr:           addr,
				SessionsDir:    sessionsDir,
				GoogleProject:  project,
				GoogleLocation: location,
			}); err != nil {
				log.Printf("Session viewer error: %v", err)
			}
		}()
	}

	// Create GenAI client.
	ctx, cancel := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Project:  project,
		Location: location,
		Backend:  genai.BackendVertexAI,
	})
	if err != nil {
		return fmt.Errorf("failed to create GenAI client: %w", err)
	}

	// Set up session directory and logging.
	sessionID := uuid.New().String()
	sessionPath := filepath.Join(sessionsDir, sessionID)
	if err := os.MkdirAll(sessionPath, 0755); err != nil {
		return fmt.Errorf("failed to create session directory: %w", err)
	}

	logFile, err := os.OpenFile(
		filepath.Join(sessionPath, "session.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644,
	)
	if err != nil {
		return fmt.Errorf("failed to open session log: %w", err)
	}
	defer func() { _ = logFile.Close() }()

	var logOut io.Writer = logFile
	if !useTUI && !useJSON {
		logOut = io.MultiWriter(os.Stdout, logFile)
	}
	log.SetOutput(secretStore.RedactingWriter(logOut))
	if selectedScenario != nil {
		log.Printf("[gherkin] Loaded scenario %q from %s (tags: %s)",
			selectedScenario.Name, selectedScenario.URI, strings.Join(selectedScenario.Tags, " "))
	}

	opts := computer.RunOptions{
		DriverKind:               driverKind,
		DriverCommand:            driverCmd,
		TargetApp:                targetApp,
		MakeGif:                  makeGif,
		MakeVideo:                makeVideo,
		ShowBrowser:              showBrowser,
		DebugScreenshots:         debugScreenshots,
		UserAgent:                ua,
		UseAXT:                   useAXT,
		UseWebMCP:                useWebMCP,
		AllowConsequentialWebMCP: allowConsequentialWebMCP,
		WebMCPIncludeDebugging:   webMCPIncludeDebugging,
		MaxTurns:                 maxTurns,
		MaxScreenshots:           maxScreenshots,
		Mode:                     mode,
		ModelName:                modelName,
		ThinkingBudget:           thinkingBudget,
		ThinkingLevel:            thinkingLevel,
		AttachURL:                attachURL,
		TabID:                    tabID,
		TabURLMatch:              tabURLMatch,
		ViewportWidth:            vpWidth,
		ViewportHeight:           vpHeight,
		Secrets:                  secretStore,
		BlockedDomains:           blockedDomains,
		Invariants:               invCfg,
		VerifyOutcomes:           verifyOutcomes,
	}

	var runErr error
	if !useTUI {
		runErr = runHeadless(ctx, client, sessionsDir, sessionID, prompt, serve, useJSON, opts)
	} else {
		runErr = runTUI(ctx, client, sessionsDir, sessionID, prompt, quitOnExit, highContrast, serve, opts)
	}
	if runErr != nil {
		return runErr
	}

	if opts.Invariants != nil || len(opts.VerifyOutcomes) > 0 {
		sv, err := computer.ReadSessionVerification(sessionPath)
		if err != nil {
			if ctx.Err() != nil && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("failed to read session verification: %w", err)
		}
		if err := writeVerificationOutput(os.Stdout, sv, useJSON); err != nil {
			return err
		}
		if !sv.Passed {
			return fmt.Errorf("verification failed (see %s)", filepath.Join(sessionPath, computer.VerificationFileName))
		}
	}
	return nil
}

// resolveVerificationOptions determines whether Layer 1 invariants and Layer 3
// Then verification are enabled for a `riptide run` invocation.
//
// Invariants default to true when running --feature (selectedScenario != nil)
// and false for raw --prompt unless --invariants was explicitly passed.
// VerifyOutcomes is populated with selectedScenario.OutcomeSteps() when
// selectedScenario != nil and --verify is true (ignored when there are no Then
// steps).
func resolveVerificationOptions(
	selectedScenario *gherkin.Scenario,
	invariantsFlag bool, invariantsChanged bool,
	verifyFlag bool,
) (*computer.InvariantConfig, []gherkin.Step) {
	enableInvariants := invariantsFlag
	if !invariantsChanged {
		enableInvariants = selectedScenario != nil
	}

	var invCfg *computer.InvariantConfig
	if enableInvariants {
		cfg := computer.DefaultInvariantConfig()
		invCfg = &cfg
	}

	var verifyOutcomes []gherkin.Step
	if selectedScenario != nil && verifyFlag {
		if outcomes := selectedScenario.OutcomeSteps(); len(outcomes) > 0 {
			verifyOutcomes = outcomes
		}
	}

	return invCfg, verifyOutcomes
}

func writeVerificationOutput(w io.Writer, sv *computer.SessionVerification, useJSON bool) error {
	if sv == nil {
		return nil
	}
	if useJSON {
		data, err := json.MarshalIndent(sv, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal verification JSON: %w", err)
		}
		_, err = fmt.Fprintln(w, string(data))
		return err
	}
	_, err := fmt.Fprint(w, formatVerificationSummary(sv))
	return err
}

// formatVerificationSummary renders a human-readable summary of Layer 1
// invariant results and Layer 3 Then step verdicts.
func formatVerificationSummary(sv *computer.SessionVerification) string {
	if sv == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	b.WriteString(separator(60))
	b.WriteString("\n")
	if sv.Passed {
		fmt.Fprintf(&b, "%s %s\n", header("Verification Verdict:"), stylePass.Render("PASS"))
	} else {
		fmt.Fprintf(&b, "%s %s\n", header("Verification Verdict:"), styleFail.Render("FAIL"))
	}
	if sv.Error != "" {
		fmt.Fprintf(&b, "  %s %s\n", styleFail.Render("Error:"), sv.Error)
	}

	if sv.Invariants != nil {
		inv := sv.Invariants
		if inv.Passed {
			fmt.Fprintf(&b, "\n%s %s %s\n",
				header("Layer 1 — Invariants:"),
				stylePass.Render("PASS"),
				muted(fmt.Sprintf("(%d checks run)", inv.ChecksRun)),
			)
		} else {
			fmt.Fprintf(&b, "\n%s %s %s\n",
				header("Layer 1 — Invariants:"),
				styleFail.Render("FAIL"),
				muted(fmt.Sprintf("(%d violation(s), %d checks run)", len(inv.Violations), inv.ChecksRun)),
			)
			for _, v := range inv.Violations {
				loc := ""
				if v.URL != "" {
					loc = " [" + v.URL + "]"
				}
				fmt.Fprintf(&b, "  %s (turn %d) %s (%s): %s%s\n",
					styleFail.Render("[FAIL]"), v.Turn, v.Kind, v.Name, v.Message, loc,
				)
			}
		}
	}

	if sv.Verification != nil {
		ver := sv.Verification
		var statusStr string
		switch {
		case !ver.Passed:
			statusStr = styleFail.Render("FAIL")
		case ver.HasUnverifiable:
			statusStr = styleWarn.Render("PASS (with unverifiable)")
		default:
			statusStr = stylePass.Render("PASS")
		}
		fmt.Fprintf(&b, "\n%s %s\n", header("Layer 3 — Then Outcomes:"), statusStr)
		if ver.Summary != "" {
			fmt.Fprintf(&b, "  %s %s\n", muted("Summary:"), ver.Summary)
		}
		for _, st := range ver.Steps {
			var badge string
			switch st.Status {
			case computer.StepVerdictPass:
				badge = stylePass.Render("[PASS]")
			case computer.StepVerdictFail:
				badge = styleFail.Render("[FAIL]")
			case computer.StepVerdictUnverifiable:
				badge = styleWarn.Render("[UNVERIFIABLE]")
			default:
				badge = styleFail.Render("[" + strings.ToUpper(string(st.Status)) + "]")
			}
			fmt.Fprintf(&b, "  %s %s\n", badge, st.Step)
			if st.Evidence != "" {
				fmt.Fprintf(&b, "         %s %s\n", muted("Evidence:"), st.Evidence)
			}
		}
	}

	b.WriteString(separator(60))
	b.WriteString("\n")
	return b.String()
}

// resolveRunPromptAndMode resolves either a raw --prompt or a single Gherkin
// scenario from --feature (filtered by --scenario / --tags) into the execution
// prompt and effective operation mode.
func resolveRunPromptAndMode(
	prompt, featurePath, scenarioFilter, tagExpr, mode string,
	modeChanged bool,
) (string, string, *gherkin.Scenario, error) {
	hasPrompt := strings.TrimSpace(prompt) != ""
	hasFeature := strings.TrimSpace(featurePath) != ""

	if hasPrompt && hasFeature {
		return "", "", nil, fmt.Errorf("cannot specify both --prompt and --feature; choose one")
	}
	if !hasPrompt && !hasFeature {
		return "", "", nil, fmt.Errorf("either --prompt or --feature is required")
	}
	if !hasFeature && (strings.TrimSpace(scenarioFilter) != "" || strings.TrimSpace(tagExpr) != "") {
		return "", "", nil, fmt.Errorf("--scenario and --tags require --feature <file.feature>")
	}

	if hasPrompt {
		return prompt, mode, nil, nil
	}

	expanded := expandHomePath(strings.TrimSpace(featurePath))
	doc, err := gherkin.ParseFile(expanded)
	if err != nil {
		return "", "", nil, err
	}

	selected, err := gherkin.SelectSingle(doc.Scenarios, gherkin.FilterOptions{
		Scenario: scenarioFilter,
		Tags:     tagExpr,
	})
	if err != nil {
		return "", "", nil, err
	}

	resolvedMode := mode
	if !modeChanged && (resolvedMode == "" || strings.EqualFold(resolvedMode, "default")) {
		resolvedMode = "bdd"
	}

	return gherkin.CompilePrompt(selected), resolvedMode, &selected, nil
}

// loadSessionSecrets parses repeatable --secret, --secret-file, and --secret-env
// flag values into a validated SecretStore.
func loadSessionSecrets(rawSpecs, fileSpecs, envSpecs []string) (*computer.SecretStore, error) {
	if len(rawSpecs) == 0 && len(fileSpecs) == 0 && len(envSpecs) == 0 {
		return nil, nil
	}

	values := make(map[string]string, len(rawSpecs)+len(fileSpecs)+len(envSpecs))
	addSecret := func(name, val string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("secret name cannot be empty")
		}
		if _, exists := values[name]; exists {
			return fmt.Errorf("duplicate secret name %q", name)
		}
		values[name] = val
		return nil
	}

	for _, spec := range rawSpecs {
		name, val, ok := strings.Cut(spec, "=")
		if !ok {
			return nil, fmt.Errorf("--secret %q must be in NAME=VALUE format", spec)
		}
		if err := addSecret(name, val); err != nil {
			return nil, err
		}
	}

	for _, spec := range fileSpecs {
		name, rawPath, ok := strings.Cut(spec, "=")
		if !ok || strings.TrimSpace(rawPath) == "" {
			return nil, fmt.Errorf("--secret-file %q must be in NAME=/path/to/file format", spec)
		}
		path := expandHomePath(strings.TrimSpace(rawPath))
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read secret file for %q: %w", strings.TrimSpace(name), err)
		}
		val := strings.TrimRight(string(data), "\r\n")
		if err := addSecret(name, val); err != nil {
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
		if err := addSecret(name, val); err != nil {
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

// knownLegacyComputerUseModels lists model names that require the "legacy"
// computer-use function-call dialect (predefined function names such as
// click_at/hover_at rather than the Gemini 3.5 Flash native names). Riptide's
// Go harness (pkg/computer/tools_standard.go) only dispatches the 3.5-style
// dialect, so runs against these models are not expected to work correctly.
// This is a warning, not a hard block, since model names and capabilities
// change over time and we don't want to reject models we don't yet know about.
var knownLegacyComputerUseModels = []string{
	"gemini-2.5-computer-use-preview-10-2025",
	"gemini-3-flash-preview",
	"gemini-3.1-pro-preview",
}

// deprecatedComputerUseModels lists 3.5-series models that are being deprecated
// in favor of gemini-helium, gemini-4-neon, gemini-4-carbon, and gemini-3.8-flash.
var deprecatedComputerUseModels = []string{
	"gemini-3.5-flash",
	"gemini-3.5-flash-lite",
}

// warnIfLegacyComputerUseModel prints a stderr warning if modelName is known
// to require the legacy computer-use function-call dialect or is deprecated.
// The run is still allowed to proceed.
func warnIfLegacyComputerUseModel(modelName string) {
	for _, legacy := range knownLegacyComputerUseModels {
		if modelName == legacy {
			fmt.Fprintf(os.Stderr,
				"%s model %q uses the legacy computer-use function-call dialect, which Riptide's harness does not support. Actions may fail or be misinterpreted. Use %q instead.\n",
				styleWarn.Render("Warning:"), modelName, computer.DefaultModelName)
			return
		}
	}
	for _, dep := range deprecatedComputerUseModels {
		if modelName == dep {
			fmt.Fprintf(os.Stderr,
				"%s model %q is being deprecated. Consider migrating to %q (latest) or %q (final 3.x Flash).\n",
				styleWarn.Render("Warning:"), modelName, computer.DefaultModelName, "gemini-3.8-flash")
			return
		}
	}
}

func runHeadless(ctx context.Context, client *genai.Client,
	sessionsDir, sessionID, prompt string, serve, useJSON bool,
	opts computer.RunOptions,
) error {
	if useJSON {
		fmt.Fprintf(os.Stderr, "Starting session: %s\n", styleID.Render(sessionID))
	} else {
		fmt.Printf("Starting session: %s\n", styleID.Render(sessionID))
	}

	safetyHandler := func(explanation string) bool {
		fmt.Printf("\n%s %s\n", styleWarn.Render("[SAFETY]"), explanation)
		fmt.Print("Proceed? (y/N): ")
		var r string
		if _, err := fmt.Scanln(&r); err != nil {
			return false
		}
		return r == "y" || r == "Y"
	}

	var observer computer.Observer
	if serve {
		observer = func(e computer.Event) {
			if b, err := json.Marshal(e); err == nil {
				viewer.BroadcastEvent(sessionID, b)
			}
		}
	}

	err := computer.Run(ctx, client, sessionsDir, sessionID, prompt, observer, safetyHandler, opts)
	if err != nil && err != context.Canceled {
		return fmt.Errorf("session failed: %w", err)
	}
	return nil
}

func runTUI(ctx context.Context, client *genai.Client,
	sessionsDir, sessionID, prompt string,
	quitOnExit, highContrast, serve bool,
	opts computer.RunOptions,
) error {
	m := tui.NewModel(sessionsDir, sessionID, quitOnExit, highContrast)
	p := tea.NewProgram(m)

	go func() {
		tuiObserver := m.GetObserver(p)
		var observer computer.Observer
		if serve {
			observer = func(e computer.Event) {
				tuiObserver(e)
				if b, err := json.Marshal(e); err == nil {
					viewer.BroadcastEvent(sessionID, b)
				}
			}
		} else {
			observer = tuiObserver
		}

		err := computer.Run(ctx, client, sessionsDir, sessionID, prompt, observer, m.GetSafetyHandler(p), opts)
		if err != nil && err != context.Canceled {
			tuiObserver(computer.Event{Type: computer.EventError,
				Message: fmt.Sprintf("Fatal: %v", err)})
		}
		if quitOnExit {
			time.Sleep(2 * time.Second)
		}
	}()

	if _, err := p.Run(); err != nil {
		return fmt.Errorf("TUI error: %w", err)
	}
	return nil
}
