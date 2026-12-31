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
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

// maxMCPDriverFrameBytes allows high-resolution Retina PNG screenshots inside
// single JSON-RPC stdio frames without hitting scanner buffer limits.
const maxMCPDriverFrameBytes = 32 * 1024 * 1024

// MCPDriverProfile selects the wire tool-mapping convention used by an external
// MCP desktop driver server.
type MCPDriverProfile string

const (
	// ProfileRiptideMacOS speaks the Riptide Swift companion contract
	// (observe_window / act_window).
	ProfileRiptideMacOS MCPDriverProfile = "macos"
	// ProfileCUADriver adapts Gemini ENVIRONMENT_DESKTOP actions onto
	// trycua/cua-driver's MCP tool surface (get_window_state / click / type_text / ...).
	ProfileCUADriver MCPDriverProfile = "cua"
)

// MCPDriverConfig configures an MCPDriver client connection.
type MCPDriverConfig struct {
	Kind          DriverKind
	Profile       MCPDriverProfile
	Command       string            // Optional explicit command string (e.g. "/path/to/riptide-macos-driver mcp").
	TargetApp     string            // Optional desktop app name or bundle ID (e.g. "Calculator", "com.ghchinoy.elvish").
	Environment   genai.Environment // Defaults to genai.EnvironmentDesktop.
	Secrets       *SecretStore
	Transport     mcp.Transport // Optional custom transport (e.g. InMemoryTransport for unit tests).
	SkipPreflight bool          // Skip permissions_status pre-flight check (for read-only observation tests).
}

// MCPDriver implements Driver by delegating Observe and Act calls to an
// external Model Context Protocol server over stdio (such as trycua/cua-driver
// or the native Swift riptide-macos-driver companion app).
type MCPDriver struct {
	name      string
	profile   MCPDriverProfile
	env       genai.Environment
	targetApp string
	secrets   *SecretStore

	client  *mcp.Client
	session *mcp.ClientSession

	mu            sync.Mutex
	width         int
	height        int
	lastCaptureID string
	available     map[string]bool
	nativeRecOn   bool
	fallbackRec   *PNGFrameRecorder
	closed        bool
}

// NewMCPDriver connects to an external MCP desktop driver (spawning Command via
// CommandTransport unless Transport is explicitly provided).
func NewMCPDriver(ctx context.Context, cfg MCPDriverConfig) (*MCPDriver, error) {
	profile := cfg.Profile
	name := string(cfg.Kind)
	if name == "" {
		name = string(DriverMCP)
	}
	if profile == "" {
		switch cfg.Kind {
		case DriverCUA:
			profile = ProfileCUADriver
		default:
			profile = ProfileRiptideMacOS
		}
	}

	env := cfg.Environment
	if env == "" {
		env = genai.EnvironmentDesktop
	}

	transport := cfg.Transport
	if transport == nil {
		cmdParts, err := resolveDriverCommand(cfg.Kind, cfg.Command)
		if err != nil {
			return nil, err
		}
		cmd := exec.Command(cmdParts[0], cmdParts[1:]...)
		transport = &mcp.CommandTransport{
			Command:           cmd,
			TerminateDuration: 3 * time.Second,
			MaxLineLength:     maxMCPDriverFrameBytes,
		}
	}

	client := mcp.NewClient(&mcp.Implementation{
		Name:    "riptide-driver-client",
		Version: "1.0.0",
	}, nil)

	connCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	session, err := client.Connect(connCtx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect MCP driver %q: %w", name, err)
	}

	avail := make(map[string]bool)
	if listRes, listErr := session.ListTools(connCtx, nil); listErr == nil {
		for _, t := range listRes.Tools {
			avail[t.Name] = true
		}
	}

	// Auto-detect profile if Kind==DriverMCP and the server exposes cua-driver tools.
	if cfg.Kind == DriverMCP && cfg.Profile == "" {
		if avail["get_window_state"] && !avail["observe_window"] {
			profile = ProfileCUADriver
		}
	}

	// Fail-fast TCC pre-flight gate before Turn 1 so missing macOS permissions
	// never waste Vertex AI tokens or fail mid-session.
	if !cfg.SkipPreflight && profile == ProfileRiptideMacOS && avail["permissions_status"] {
		if preflightErr := verifyMacOSPermissions(connCtx, session); preflightErr != nil {
			_ = session.Close()
			return nil, preflightErr
		}
	}

	return &MCPDriver{
		name:      name,
		profile:   profile,
		env:       env,
		targetApp: strings.TrimSpace(cfg.TargetApp),
		secrets:   cfg.Secrets,
		client:    client,
		session:   session,
		width:     1280,
		height:    800,
		available: avail,
	}, nil
}

func resolveDriverCommand(kind DriverKind, rawCmd string) ([]string, error) {
	if trimmed := strings.TrimSpace(rawCmd); trimmed != "" {
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			return nil, errors.New("empty driver command")
		}
		return fields, nil
	}

	switch kind {
	case DriverCUA:
		bin, err := exec.LookPath("cua-driver")
		if err != nil {
			return nil, fmt.Errorf("cua-driver not found on PATH (install from https://cua.ai/driver/install.sh or pass --driver-cmd): %w", err)
		}
		return []string{bin, "mcp"}, nil
	case DriverMacOS:
		bin, err := exec.LookPath("riptide-macos-driver")
		if err != nil {
			return nil, fmt.Errorf("riptide-macos-driver not found on PATH (install the Swift macOS companion or pass --driver-cmd): %w", err)
		}
		return []string{bin, "mcp"}, nil
	default:
		return nil, fmt.Errorf("driver %q requires --driver-cmd (e.g. --driver-cmd \"cua-driver mcp\")", kind)
	}
}

func (d *MCPDriver) Name() string                   { return d.name }
func (d *MCPDriver) Environment() genai.Environment { return d.env }
func (d *MCPDriver) SupportsWebMCP() bool           { return false }

func (d *MCPDriver) Viewport() (int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.width, d.height
}

func (d *MCPDriver) Observe(ctx context.Context, opts ObserveOptions) (*Observation, error) {
	toolName := "observe_window"
	args := map[string]any{
		"include_axt": opts.IncludeAXT,
	}
	if d.profile == ProfileCUADriver {
		toolName = "get_window_state"
		if !d.available[toolName] && d.available["screenshot"] {
			toolName = "screenshot"
		}
		args = map[string]any{}
	}
	if d.targetApp != "" {
		args["app"] = d.targetApp
	}

	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := d.session.CallTool(callCtx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		return nil, fmt.Errorf("MCP driver %s(%s) failed: %w", d.name, toolName, err)
	}
	if res.IsError {
		return nil, fmt.Errorf("MCP driver %s(%s) error: %s", d.name, toolName, d.secrets.RedactString(extractMCPText(res)))
	}

	obs := &Observation{}
	var textPayload string
	for _, c := range res.Content {
		switch content := c.(type) {
		case *mcp.ImageContent:
			if len(content.Data) > 0 && len(obs.Screenshot) == 0 {
				obs.Screenshot = content.Data
			}
		case *mcp.TextContent:
			if textPayload == "" {
				textPayload = content.Text
			}
		}
	}

	if textPayload != "" {
		var meta struct {
			CaptureID string `json:"capture_id"`
			Location  string `json:"location"`
			Title     string `json:"title"`
			App       string `json:"app"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			AXTree    any    `json:"ax_tree"`
			Elements  any    `json:"elements"`
		}
		if err := json.Unmarshal([]byte(textPayload), &meta); err == nil {
			obs.CaptureID = meta.CaptureID
			switch {
			case meta.Location != "":
				obs.Location = meta.Location
			case meta.App != "" && meta.Title != "":
				obs.Location = meta.App + " — " + meta.Title
			case meta.Title != "":
				obs.Location = meta.Title
			case meta.App != "":
				obs.Location = meta.App
			}
			if meta.Width > 0 {
				obs.Width = meta.Width
			}
			if meta.Height > 0 {
				obs.Height = meta.Height
			}
			if opts.IncludeAXT {
				axSource := meta.AXTree
				if axSource == nil {
					axSource = meta.Elements
				}
				if axSource != nil {
					if raw, mErr := json.Marshal(axSource); mErr == nil {
						obs.AXTreeJSON = d.secrets.RedactString(string(raw))
					}
				}
			}
		}
	}

	d.mu.Lock()
	if obs.Width > 0 && obs.Height > 0 {
		d.width = obs.Width
		d.height = obs.Height
	} else {
		obs.Width = d.width
		obs.Height = d.height
	}
	if obs.CaptureID != "" {
		d.lastCaptureID = obs.CaptureID
	}
	rec := d.fallbackRec
	d.mu.Unlock()

	if rec != nil && len(obs.Screenshot) > 0 {
		rec.PushFrame(obs.Screenshot)
	}

	obs.Location = d.secrets.RedactString(obs.Location)
	return obs, nil
}

func (d *MCPDriver) Act(ctx context.Context, call *genai.FunctionCall) (map[string]any, error) {
	if call == nil {
		return nil, errors.New("nil FunctionCall")
	}
	action := resolveFunctionCallAction(call)
	if action == "" {
		return nil, errors.New("empty action name")
	}

	// Substitute any {{secret:NAME}} tokens at the last millisecond before
	// dispatching to the local desktop driver.
	rawArgs := call.Args
	if rawArgs == nil {
		rawArgs = map[string]any{}
	}
	resolvedArgs, _, err := d.secrets.ResolveArgs(rawArgs)
	if err != nil {
		return nil, fmt.Errorf("resolve secret placeholder for desktop action %q: %w", action, err)
	}

	d.mu.Lock()
	width, height, capID := d.width, d.height, d.lastCaptureID
	d.mu.Unlock()

	// Handle wait locally without an extra MCP round-trip.
	if action == "wait" {
		secs := int(asFloat(resolvedArgs["seconds"], 1))
		if secs < 0 {
			secs = 0
		}
		if secs > 30 {
			secs = 30
		}
		select {
		case <-time.After(time.Duration(secs) * time.Second):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return map[string]any{"output": fmt.Sprintf("waited %ds", secs)}, nil
	}

	var toolName string
	var toolArgs map[string]any

	switch d.profile {
	case ProfileCUADriver:
		toolName, toolArgs = mapActionToCUADriver(action, resolvedArgs, width, height, capID, d.targetApp)
	default:
		// Riptide canonical desktop driver contract (Swift companion riptide-macos-driver).
		toolName = "act_window"
		denorm := denormalizeDesktopArgs(resolvedArgs, width, height)
		toolArgs = map[string]any{
			"action": action,
			"args":   denorm,
		}
		if capID != "" {
			toolArgs["capture_id"] = capID
		}
		if d.targetApp != "" {
			toolArgs["app"] = d.targetApp
		}
	}

	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := d.session.CallTool(callCtx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: toolArgs,
	})
	if err != nil {
		return nil, fmt.Errorf("MCP driver %s(%s) failed: %w", d.name, toolName, err)
	}

	text := d.secrets.RedactString(extractMCPText(res))
	if res.IsError {
		return nil, fmt.Errorf("MCP driver %s(%s) error: %s", d.name, toolName, text)
	}

	out := map[string]any{"output": text}
	if text != "" {
		var parsed any
		if json.Unmarshal([]byte(text), &parsed) == nil {
			out["output"] = d.secrets.RedactAny(parsed)
		}
	}
	if _, hasSafety := rawArgs["safety_decision"]; hasSafety {
		out["safety_acknowledgement"] = true
	}
	return out, nil
}

// StartRecording begins native SCStream MP4 recording when the connected MCP
// driver exposes `start_recording`/`stop_recording` (e.g. riptide-macos-driver),
// or falls back to piping observed PNG frames into ffmpeg.
func (d *MCPDriver) StartRecording(ctx context.Context, outputPath string) error {
	absPath, err := filepath.Abs(outputPath)
	if err != nil {
		absPath = outputPath
	}

	d.mu.Lock()
	useNative := d.available["start_recording"] && d.available["stop_recording"]
	targetApp := d.targetApp
	d.mu.Unlock()

	if useNative {
		args := map[string]any{
			"output_path": absPath,
			"fps":         10,
		}
		if targetApp != "" {
			args["app"] = targetApp
		}
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		res, callErr := d.session.CallTool(callCtx, &mcp.CallToolParams{
			Name:      "start_recording",
			Arguments: args,
		})
		if callErr != nil {
			return fmt.Errorf("MCP driver %s(start_recording) failed: %w", d.name, callErr)
		}
		if res.IsError {
			return fmt.Errorf("MCP driver %s(start_recording) error: %s", d.name, d.secrets.RedactString(extractMCPText(res)))
		}
		d.mu.Lock()
		d.nativeRecOn = true
		d.mu.Unlock()
		return nil
	}

	rec, err := StartPNGFrameRecorder(absPath)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.fallbackRec = rec
	d.mu.Unlock()
	return nil
}

// StopRecording finalizes active native or fallback video capture.
func (d *MCPDriver) StopRecording(ctx context.Context) (ScreencastStats, error) {
	d.mu.Lock()
	useNative := d.nativeRecOn
	d.nativeRecOn = false
	rec := d.fallbackRec
	d.fallbackRec = nil
	d.mu.Unlock()

	if rec != nil {
		return rec.Stop()
	}
	if !useNative || d.session == nil {
		return ScreencastStats{}, nil
	}

	stopCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := d.session.CallTool(stopCtx, &mcp.CallToolParams{
		Name:      "stop_recording",
		Arguments: map[string]any{},
	})
	if err != nil {
		return ScreencastStats{}, fmt.Errorf("MCP driver %s(stop_recording) failed: %w", d.name, err)
	}
	if res.IsError {
		return ScreencastStats{}, fmt.Errorf("MCP driver %s(stop_recording) error: %s", d.name, d.secrets.RedactString(extractMCPText(res)))
	}

	var parsed struct {
		Frames  int `json:"frames"`
		Dropped int `json:"dropped"`
	}
	_ = json.Unmarshal([]byte(extractMCPText(res)), &parsed)
	return ScreencastStats{Frames: parsed.Frames, Dropped: parsed.Dropped}, nil
}

func (d *MCPDriver) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	rec := d.fallbackRec
	d.fallbackRec = nil
	d.mu.Unlock()
	if rec != nil {
		_, _ = rec.Stop()
	}
	if d.session != nil {
		return d.session.Close()
	}
	return nil
}

func verifyMacOSPermissions(ctx context.Context, session *mcp.ClientSession) error {
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "permissions_status",
		Arguments: map[string]any{"prompt": false},
	})
	if err != nil {
		return fmt.Errorf("macOS driver pre-flight permissions_status failed: %w", err)
	}
	if res.IsError {
		return fmt.Errorf("macOS driver pre-flight error: %s", extractMCPText(res))
	}

	var report struct {
		Accessibility   bool `json:"accessibility"`
		PostEvent       bool `json:"post_event"`
		ScreenRecording bool `json:"screen_recording"`
		Ready           bool `json:"ready"`
		ResponsibleApp  *struct {
			Name       string `json:"name"`
			BundlePath string `json:"bundle_path"`
		} `json:"responsible_app"`
		Guidance []string `json:"guidance"`
	}
	raw := extractMCPText(res)
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		return nil
	}
	if report.Ready {
		return nil
	}

	var missing []string
	if !report.Accessibility {
		missing = append(missing, "Accessibility")
	}
	if !report.PostEvent {
		missing = append(missing, "Post Event")
	}
	if !report.ScreenRecording {
		missing = append(missing, "Screen Recording")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "macOS driver pre-flight failed — missing TCC grant(s): %s.", strings.Join(missing, ", "))
	if report.ResponsibleApp != nil && report.ResponsibleApp.BundlePath != "" {
		fmt.Fprintf(&b, " Responsible app: %s (%s).", report.ResponsibleApp.Name, report.ResponsibleApp.BundlePath)
	}
	if len(report.Guidance) > 0 {
		fmt.Fprintf(&b, " %s", strings.Join(report.Guidance, " "))
	}
	b.WriteString(" Run `riptide-macos-driver setup` (or `riptide-macos-driver doctor`) to configure and verify permissions before retrying.")
	return errors.New(b.String())
}

func extractMCPText(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && tc.Text != "" {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// denormalizeDesktopArgs converts Gemini's 0-1000 coordinates into logical pixel
// coordinates while preserving all non-coordinate fields.
func denormalizeDesktopArgs(args map[string]any, width, height int) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
	}
	if x, ok := toNumber(args["x"]); ok {
		out["x"] = scaleCoord(x, width)
	}
	if y, ok := toNumber(args["y"]); ok {
		out["y"] = scaleCoord(y, height)
	}
	if sx, ok := toNumber(args["start_x"]); ok {
		out["start_x"] = scaleCoord(sx, width)
	}
	if sy, ok := toNumber(args["start_y"]); ok {
		out["start_y"] = scaleCoord(sy, height)
	}
	if ex, ok := toNumber(args["end_x"]); ok {
		out["end_x"] = scaleCoord(ex, width)
	}
	if ey, ok := toNumber(args["end_y"]); ok {
		out["end_y"] = scaleCoord(ey, height)
	}
	return out
}

// mapActionToCUADriver translates a Gemini ENVIRONMENT_DESKTOP action into a
// trycua/cua-driver MCP tool name and denormalized argument map.
func mapActionToCUADriver(action string, args map[string]any, width, height int, captureID, targetApp string) (string, map[string]any) {
	out := map[string]any{}
	if captureID != "" {
		out["capture_id"] = captureID
	}
	if targetApp != "" {
		out["app"] = targetApp
	}

	copyPoint := func() {
		if x, ok := toNumber(args["x"]); ok {
			out["x"] = scaleCoord(x, width)
		}
		if y, ok := toNumber(args["y"]); ok {
			out["y"] = scaleCoord(y, height)
		}
	}

	switch action {
	case "click", "left_click":
		copyPoint()
		out["button"] = "left"
		return "click", out
	case "double_click":
		copyPoint()
		out["button"] = "left"
		out["clicks"] = 2
		return "click", out
	case "triple_click":
		copyPoint()
		out["button"] = "left"
		out["clicks"] = 3
		return "click", out
	case "right_click":
		copyPoint()
		out["button"] = "right"
		return "click", out
	case "middle_click":
		copyPoint()
		out["button"] = "middle"
		return "click", out
	case "move", "hover":
		copyPoint()
		return "move_cursor", out
	case "type", "type_text":
		if txt, ok := args["text"].(string); ok {
			out["text"] = txt
		}
		if pe, ok := args["press_enter"].(bool); ok && pe {
			out["press_enter"] = true
		}
		return "type_text", out
	case "press_key", "press_keys":
		if k, ok := args["key"].(string); ok {
			out["key"] = k
		} else if ks, ok := args["keys"]; ok {
			out["keys"] = ks
		}
		return "press_key", out
	case "hotkey", "key_combination":
		if ks, ok := args["keys"]; ok {
			out["keys"] = ks
		}
		return "hotkey", out
	case "scroll":
		copyPoint()
		if dir, ok := args["direction"].(string); ok {
			out["direction"] = dir
		}
		if mag, ok := toNumber(args["magnitude_in_pixels"]); ok {
			out["amount"] = int(math.Round(mag))
		} else if mag, ok := toNumber(args["magnitude"]); ok {
			out["amount"] = int(math.Round(mag))
		}
		return "scroll", out
	case "drag_and_drop", "left_click_drag":
		if sx, ok := toNumber(args["start_x"]); ok {
			out["start_x"] = scaleCoord(sx, width)
		}
		if sy, ok := toNumber(args["start_y"]); ok {
			out["start_y"] = scaleCoord(sy, height)
		}
		if ex, ok := toNumber(args["end_x"]); ok {
			out["end_x"] = scaleCoord(ex, width)
		}
		if ey, ok := toNumber(args["end_y"]); ok {
			out["end_y"] = scaleCoord(ey, height)
		}
		return "drag", out
	default:
		for k, v := range denormalizeDesktopArgs(args, width, height) {
			out[k] = v
		}
		return action, out
	}
}

func scaleCoord(norm float64, dim int) int {
	if dim <= 0 {
		return int(math.Round(norm))
	}
	return int(math.Round((norm / 1000.0) * float64(dim)))
}

func toNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func asFloat(v any, fallback float64) float64 {
	if f, ok := toNumber(v); ok {
		return f
	}
	return fallback
}
