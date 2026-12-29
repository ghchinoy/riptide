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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

// browserHandle owns one stateful Mode B Chrome session (managed or attached).
type browserHandle struct {
	id          string
	width       int
	height      int
	secrets     *computer.SecretStore
	includeDbg  bool
	allocCancel context.CancelFunc
	ctxCancel   context.CancelFunc
	browserCtx  context.Context

	mu                 sync.Mutex
	captureSeq         int
	lastCaptureID      string
	lastWebMCPDigest   string
	lastWebMCPHasTools bool
	lastUsed           time.Time
	closed             bool
}

func (h *browserHandle) touchLocked(now time.Time) {
	h.lastUsed = now
}

// WebMCPToolsMode controls how WebMCP tool schemas are included in Mode B
// browser snapshots.
type WebMCPToolsMode string

const (
	// WebMCPToolsOnChange includes full schemas on first discovery and whenever
	// the tool catalog changes; subsequent unchanged snapshots return compact
	// tool names only.
	WebMCPToolsOnChange WebMCPToolsMode = "on_change"
	// WebMCPToolsFull always includes full WebMCP tool schemas.
	WebMCPToolsFull WebMCPToolsMode = "full"
	// WebMCPToolsNames includes only compact tool names and revision.
	WebMCPToolsNames WebMCPToolsMode = "names"
	// WebMCPToolsNone skips WebMCP tool discovery in the snapshot.
	WebMCPToolsNone WebMCPToolsMode = "none"
)

func parseWebMCPToolsMode(raw string) (WebMCPToolsMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(WebMCPToolsOnChange):
		return WebMCPToolsOnChange, nil
	case string(WebMCPToolsFull):
		return WebMCPToolsFull, nil
	case string(WebMCPToolsNames):
		return WebMCPToolsNames, nil
	case string(WebMCPToolsNone):
		return WebMCPToolsNone, nil
	default:
		return "", fmt.Errorf("invalid webmcp_tools_mode %q (expected on_change, full, names, or none)", raw)
	}
}

func (h *browserHandle) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.mu.Unlock()

	if h.ctxCancel != nil {
		h.ctxCancel()
	}
	if h.allocCancel != nil {
		h.allocCancel()
	}
}

func (h *browserHandle) nextCaptureIDLocked() string {
	h.captureSeq++
	h.lastCaptureID = fmt.Sprintf("cap-%d", h.captureSeq)
	return h.lastCaptureID
}

// --- Mode B Tool Schemas ---

type browserOpenInput struct {
	URL               string   `json:"url,omitempty" jsonschema:"Initial URL to navigate to (optional when attach_url is used)"`
	AttachURL         string   `json:"attach_url,omitempty" jsonschema:"CDP endpoint of an already-running Chrome instance"`
	TabID             string   `json:"tab_id,omitempty" jsonschema:"Target ID to attach to (requires attach_url)"`
	TabURLMatch       string   `json:"tab_url_match,omitempty" jsonschema:"URL substring to match an open tab (requires attach_url)"`
	Width             int      `json:"width,omitempty" jsonschema:"Viewport width in CSS pixels (default 1280)"`
	Height            int      `json:"height,omitempty" jsonschema:"Viewport height in CSS pixels (default 1024)"`
	ShowBrowser       bool     `json:"show_browser,omitempty" jsonschema:"Show visible Chrome window instead of headless mode"`
	IncludeAXT        bool     `json:"include_axt,omitempty" jsonschema:"Include simplified accessibility tree in the initial observation"`
	IncludeScreenshot *bool    `json:"include_screenshot,omitempty" jsonschema:"Include initial PNG screenshot ImageContent (default true)"`
	IncludeDebugging  bool     `json:"include_debugging,omitempty" jsonschema:"Expose annotations.debugging WebMCP tools on this handle"`
	WebMCPToolsMode   string   `json:"webmcp_tools_mode,omitempty" jsonschema:"WebMCP tool payload mode: on_change (default; full schemas on first capture/change, compact names otherwise), full, names, or none"`
	SecretFiles       []string `json:"secret_files,omitempty" jsonschema:"Session secrets loaded from disk as NAME=/path/to/file (usable as {{secret:NAME}} in browser_act)"`
	SecretEnvs        []string `json:"secret_envs,omitempty" jsonschema:"Session secrets loaded from env vars as NAME=ENV_VAR or ENV_VAR"`
}

type browserSnapshot struct {
	HandleID           string                  `json:"handle_id"`
	CaptureID          string                  `json:"capture_id"`
	URL                string                  `json:"url"`
	Title              string                  `json:"title,omitempty"`
	Width              int                     `json:"width"`
	Height             int                     `json:"height"`
	WebMCPRevision     int64                   `json:"webmcp_revision,omitempty"`
	WebMCPToolsChanged bool                    `json:"webmcp_tools_changed,omitempty"`
	WebMCPToolNames    []string                `json:"webmcp_tool_names,omitempty"`
	WebMCPTools        []computer.WebMCPTool   `json:"webmcp_tools,omitempty"`
	AXTree             []computer.SimpleAXNode `json:"ax_tree,omitempty"`
}

type browserObserveInput struct {
	HandleID          string `json:"handle_id" jsonschema:"Open browser handle ID returned by browser_open"`
	IncludeAXT        bool   `json:"include_axt,omitempty" jsonschema:"Include simplified interactive accessibility tree"`
	IncludeScreenshot *bool  `json:"include_screenshot,omitempty" jsonschema:"Include PNG screenshot ImageContent (default true)"`
	WebMCPToolsMode   string `json:"webmcp_tools_mode,omitempty" jsonschema:"WebMCP tool payload mode: on_change (default; compact names when unchanged, full schemas on change), full, names, or none"`
}

type browserActInput struct {
	HandleID           string         `json:"handle_id" jsonschema:"Open browser handle ID returned by browser_open"`
	Action             string         `json:"action" jsonschema:"Action name: click, double_click, right_click, middle_click, hover, type, press_key, hotkey, scroll, drag_and_drop, navigate, go_back, go_forward, wait, get_page_layout, get_computed_style, webmcp_list_tools, webmcp_execute_tool"`
	Args               map[string]any `json:"args,omitempty" jsonschema:"Action arguments (normalized 0-1000 coords for visual actions): click/double_click/right_click/hover/get_computed_style={x,y}; type={text, x?, y?, clear_before_typing?, press_enter?}; press_key/hotkey={key}; scroll={direction: up|down|left|right, magnitude?} or {delta_x, delta_y}; drag_and_drop={x, y, destination_x, destination_y}; navigate={url}; wait={seconds}; webmcp_execute_tool={name, args}"`
	ExpectedCaptureID  string         `json:"expected_capture_id,omitempty" jsonschema:"Optional capture_id from last observation; rejects action if the handle state has advanced"`
	AllowConsequential bool           `json:"allow_consequential,omitempty" jsonschema:"Allow webmcp_execute_tool calls marked consequentialHint=true (default false, fail-closed)"`
	IncludeAXT         bool           `json:"include_axt,omitempty" jsonschema:"Include post-action accessibility tree"`
	IncludeScreenshot  *bool          `json:"include_screenshot,omitempty" jsonschema:"Include post-action PNG screenshot ImageContent (default true)"`
	WebMCPToolsMode    string         `json:"webmcp_tools_mode,omitempty" jsonschema:"WebMCP tool payload mode: on_change (default; compact names when unchanged, full schemas on change), full, names, or none"`
}

type browserActOutput struct {
	ActionResult map[string]any  `json:"action_result"`
	Snapshot     browserSnapshot `json:"snapshot"`
}

type browserCloseInput struct {
	HandleID string `json:"handle_id" jsonschema:"Open browser handle ID to close or detach"`
}

type browserCloseOutput struct {
	HandleID string `json:"handle_id"`
	Closed   bool   `json:"closed"`
}

func (s *Server) registerDriverTools() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "browser_open",
		Description: "Open a stateful Chrome browser session (managed headless or attached via CDP) and return handle_id, capture_id, WebMCP tools, and an initial PNG screenshot.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(false)},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleBrowserOpen))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "browser_observe",
		Description: "Capture a synchronized observation (capture_id, URL, title, WebMCP tools, optional AXTree, and PNG screenshot) for an open browser handle.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeRead, s.handleBrowserObserve))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "browser_act",
		Description: "Execute a single computer-use or WebMCP action against an open browser handle (with optional expected_capture_id staleness check, Shadow DOM typing, secret substitution, and fail-closed consequentialHint guard) and return the updated observation + PNG screenshot.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: boolPtr(true)},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleBrowserAct))

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "browser_close",
		Description: "Close a managed browser handle or detach cleanly from an attached Chrome tab.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
	}, scopeGate(s.cfg.RequireAuthScopes, ScopeExec, s.handleBrowserClose))
}

func (s *Server) handleBrowserOpen(_ context.Context, _ *mcp.CallToolRequest, in browserOpenInput) (*mcp.CallToolResult, browserSnapshot, error) {
	toolsMode, err := parseWebMCPToolsMode(in.WebMCPToolsMode)
	if err != nil {
		return nil, browserSnapshot{}, err
	}
	secrets, err := loadSecretsFromRefs(in.SecretFiles, in.SecretEnvs)
	if err != nil {
		return nil, browserSnapshot{}, err
	}

	// Reap expired handles before checking the concurrent handle cap so
	// abandoned sessions do not block new browser_open requests.
	s.reapIdleHandles(time.Now())
	if s.cfg.MaxBrowserHandles > 0 {
		s.handlesMu.Lock()
		active := len(s.handles)
		s.handlesMu.Unlock()
		if active >= s.cfg.MaxBrowserHandles {
			return nil, browserSnapshot{}, fmt.Errorf("maximum concurrent browser handles (%d) reached; close an existing handle via browser_close first", s.cfg.MaxBrowserHandles)
		}
	}

	width, height := in.Width, in.Height
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 1024
	}

	// Browser handles outlive a single MCP tool call request; tie their lifetime
	// to Server.Close() / browser_close rather than the per-call request context.
	baseCtx := context.Background()
	var allocCtx context.Context
	var allocCancel context.CancelFunc
	var targetID target.ID
	attaching := false

	if in.AttachURL != "" {
		allocCtx, allocCancel = remote.NewAllocator(baseCtx, in.AttachURL)
		tid, err := computer.ResolveTargetID(allocCtx, in.TabID, in.TabURLMatch)
		if err != nil {
			allocCancel()
			return nil, browserSnapshot{}, err
		}
		targetID = tid
		attaching = tid != ""
	} else {
		execOpts := append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.WindowSize(width, height),
			chromedp.NoSandbox,
			chromedp.DisableGPU,
			chromedp.UserAgent(s.cfg.DefaultUserAgent),
		)
		if in.ShowBrowser {
			execOpts = append(execOpts, chromedp.Flag("headless", false))
		} else {
			execOpts = append(execOpts, chromedp.Headless)
		}
		allocCtx, allocCancel = chromedp.NewExecAllocator(baseCtx, execOpts...)
	}

	var ctxOpts []chromedp.ContextOption
	if targetID != "" {
		ctxOpts = append(ctxOpts, chromedp.WithTargetID(targetID))
	}
	if attaching {
		ctxOpts = append(ctxOpts, chromedp.WithDetachOnCancel())
	}

	bCtx, bCancel := chromedp.NewContext(allocCtx, ctxOpts...)
	bCtx = computer.WithSecretStore(bCtx, secrets)

	h := &browserHandle{
		id:          uuid.New().String(),
		width:       width,
		height:      height,
		secrets:     secrets,
		includeDbg:  in.IncludeDebugging,
		allocCancel: allocCancel,
		ctxCancel:   bCancel,
		browserCtx:  bCtx,
		lastUsed:    time.Now(),
	}

	// Initialize the browser target on the long-lived bCtx first so cancelling
	// initCtx never tears down the Chrome session.
	if err := chromedp.Do(bCtx, chromedp.Func(func(context.Context, *chromedp.Target) error { return nil })); err != nil {
		h.close()
		return nil, browserSnapshot{}, fmt.Errorf("initialize browser target: %w", err)
	}

	initCtx, initCancel := context.WithTimeout(bCtx, 30*time.Second)
	defer initCancel()

	if !attaching {
		if err := chromedp.Do(initCtx, chromedp.EmulateViewport(int64(width), int64(height))); err != nil {
			h.close()
			return nil, browserSnapshot{}, fmt.Errorf("initialize viewport: %w", err)
		}
	} else {
		if dims, err := chromedp.Run(initCtx, chromedp.Evaluate[[]int](`[window.innerWidth, window.innerHeight]`)); err == nil && len(dims) == 2 && dims[0] > 0 && dims[1] > 0 {
			h.width, h.height = dims[0], dims[1]
		}
	}

	if strings.TrimSpace(in.URL) != "" {
		if err := chromedp.Do(initCtx,
			chromedp.Navigate(in.URL),
			chromedp.WaitReady(chromedp.CSS("body")),
			chromedp.Sleep(400*time.Millisecond),
		); err != nil {
			h.close()
			return nil, browserSnapshot{}, fmt.Errorf("navigate %q: %w", in.URL, err)
		}
	}

	s.handlesMu.Lock()
	if s.cfg.MaxBrowserHandles > 0 && len(s.handles) >= s.cfg.MaxBrowserHandles {
		s.handlesMu.Unlock()
		h.close()
		return nil, browserSnapshot{}, fmt.Errorf("maximum concurrent browser handles (%d) reached; close an existing handle via browser_close first", s.cfg.MaxBrowserHandles)
	}
	s.handles[h.id] = h
	s.handlesMu.Unlock()

	wantShot := true
	if in.IncludeScreenshot != nil {
		wantShot = *in.IncludeScreenshot
	}

	h.mu.Lock()
	snap, png, err := h.captureLocked(in.IncludeAXT, wantShot, toolsMode)
	h.mu.Unlock()
	if err != nil {
		s.deleteHandle(h.id)
		h.close()
		return nil, browserSnapshot{}, err
	}

	if len(png) > 0 {
		res, err := jsonWithScreenshot(snap, png)
		return res, snap, err
	}
	return nil, snap, nil
}

func (s *Server) handleBrowserObserve(_ context.Context, _ *mcp.CallToolRequest, in browserObserveInput) (*mcp.CallToolResult, browserSnapshot, error) {
	toolsMode, err := parseWebMCPToolsMode(in.WebMCPToolsMode)
	if err != nil {
		return nil, browserSnapshot{}, err
	}
	h, err := s.getHandle(in.HandleID)
	if err != nil {
		return nil, browserSnapshot{}, err
	}

	wantShot := true
	if in.IncludeScreenshot != nil {
		wantShot = *in.IncludeScreenshot
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, browserSnapshot{}, fmt.Errorf("browser handle %q is closed", in.HandleID)
	}
	h.touchLocked(time.Now())

	snap, png, err := h.captureLocked(in.IncludeAXT, wantShot, toolsMode)
	if err != nil {
		return nil, browserSnapshot{}, err
	}
	if len(png) > 0 {
		res, err := jsonWithScreenshot(snap, png)
		return res, snap, err
	}
	return nil, snap, nil
}

func (s *Server) handleBrowserAct(_ context.Context, _ *mcp.CallToolRequest, in browserActInput) (*mcp.CallToolResult, browserActOutput, error) {
	if strings.TrimSpace(in.Action) == "" {
		return nil, browserActOutput{}, errors.New("action is required")
	}
	toolsMode, err := parseWebMCPToolsMode(in.WebMCPToolsMode)
	if err != nil {
		return nil, browserActOutput{}, err
	}
	h, err := s.getHandle(in.HandleID)
	if err != nil {
		return nil, browserActOutput{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, browserActOutput{}, fmt.Errorf("browser handle %q is closed", in.HandleID)
	}
	h.touchLocked(time.Now())
	if in.ExpectedCaptureID != "" && in.ExpectedCaptureID != h.lastCaptureID {
		return nil, browserActOutput{}, fmt.Errorf("stale capture_id %q (current is %q); call browser_observe first", in.ExpectedCaptureID, h.lastCaptureID)
	}

	actCtx := computer.WithWebMCPRuntime(h.browserCtx, computer.WebMCPRuntimeConfig{
		AllowConsequential: in.AllowConsequential,
		IncludeDebugging:   h.includeDbg,
		SafetyHandler:      func(string) bool { return false },
	})

	args := in.Args
	if args == nil {
		args = map[string]any{}
	}
	fc := &genai.FunctionCall{
		Name: in.Action,
		Args: args,
	}

	execRes, err := computer.Execute(actCtx, fc, h.width, h.height)
	if err != nil {
		if errors.Is(err, computer.ErrWebMCPConsequentialDenied) && !in.AllowConsequential {
			return nil, browserActOutput{}, fmt.Errorf("action %q failed: %w (pass allow_consequential=true after explicit user confirmation)", in.Action, err)
		}
		return nil, browserActOutput{}, fmt.Errorf("action %q failed: %w", in.Action, err)
	}
	// Redact any configured session secrets from the returned action payload.
	if redacted, ok := h.secrets.RedactAny(execRes).(map[string]any); ok {
		execRes = redacted
	}

	// Brief settle wait so DOM / WebMCP mutations paint before post-action capture.
	settleCtx, settleCancel := context.WithTimeout(h.browserCtx, 2*time.Second)
	_ = chromedp.Do(settleCtx, chromedp.Sleep(250*time.Millisecond))
	settleCancel()

	wantShot := true
	if in.IncludeScreenshot != nil {
		wantShot = *in.IncludeScreenshot
	}
	snap, png, err := h.captureLocked(in.IncludeAXT, wantShot, toolsMode)
	if err != nil {
		return nil, browserActOutput{}, err
	}

	out := browserActOutput{
		ActionResult: execRes,
		Snapshot:     snap,
	}
	if len(png) > 0 {
		res, err := jsonWithScreenshot(out, png)
		return res, out, err
	}
	return nil, out, nil
}

func (s *Server) handleBrowserClose(_ context.Context, _ *mcp.CallToolRequest, in browserCloseInput) (*mcp.CallToolResult, browserCloseOutput, error) {
	if strings.TrimSpace(in.HandleID) == "" {
		return nil, browserCloseOutput{}, errors.New("handle_id is required")
	}
	h := s.deleteHandle(in.HandleID)
	if h == nil {
		return nil, browserCloseOutput{HandleID: in.HandleID, Closed: false}, nil
	}
	h.close()
	return nil, browserCloseOutput{HandleID: in.HandleID, Closed: true}, nil
}

func (s *Server) getHandle(id string) (*browserHandle, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("handle_id is required")
	}
	s.handlesMu.Lock()
	h := s.handles[id]
	s.handlesMu.Unlock()
	if h == nil {
		return nil, fmt.Errorf("unknown browser handle %q", id)
	}
	return h, nil
}

func (s *Server) deleteHandle(id string) *browserHandle {
	s.handlesMu.Lock()
	h := s.handles[id]
	delete(s.handles, id)
	s.handlesMu.Unlock()
	return h
}

// reapIdleHandles closes and removes any Mode B browser handles whose lastUsed
// timestamp exceeds cfg.BrowserHandleIdleTTL. Returns the count evicted.
func (s *Server) reapIdleHandles(now time.Time) int {
	ttl := s.cfg.BrowserHandleIdleTTL
	if ttl <= 0 {
		return 0
	}

	s.handlesMu.Lock()
	var expired []*browserHandle
	for id, h := range s.handles {
		h.mu.Lock()
		idle := !h.closed && !h.lastUsed.IsZero() && now.Sub(h.lastUsed) >= ttl
		h.mu.Unlock()
		if idle {
			expired = append(expired, h)
			delete(s.handles, id)
		}
	}
	s.handlesMu.Unlock()

	for _, h := range expired {
		h.close()
	}
	return len(expired)
}

func (h *browserHandle) captureLocked(includeAXT, includeScreenshot bool, toolsMode WebMCPToolsMode) (browserSnapshot, []byte, error) {
	capID := h.nextCaptureIDLocked()
	snap := browserSnapshot{
		HandleID:  h.id,
		CaptureID: capID,
		Width:     h.width,
		Height:    h.height,
	}

	opCtx, cancel := context.WithTimeout(h.browserCtx, 15*time.Second)
	defer cancel()

	if u, err := chromedp.Run(opCtx, chromedp.Location()); err == nil {
		snap.URL = h.secrets.RedactString(u)
	}
	if t, err := chromedp.Run(opCtx, chromedp.Title()); err == nil {
		snap.Title = h.secrets.RedactString(t)
	}

	if toolsMode != WebMCPToolsNone {
		if tools, rev, err := computer.DiscoverWebMCPTools(opCtx); err == nil {
			filtered := computer.FilterWebMCPTools(tools, h.includeDbg)
			h.populateWebMCPSnapshotLocked(&snap, filtered, rev, toolsMode)
		}
	}

	if includeAXT {
		if nodes, err := computer.GetAccessibilityTree(opCtx); err == nil {
			snap.AXTree = nodes
		}
	}

	var png []byte
	if includeScreenshot {
		var err error
		png, err = chromedp.Run(opCtx, chromedp.CaptureScreenshot())
		if err != nil {
			return browserSnapshot{}, nil, fmt.Errorf("capture screenshot: %w", err)
		}
	}

	return snap, png, nil
}

func (h *browserHandle) populateWebMCPSnapshotLocked(snap *browserSnapshot, tools []computer.WebMCPTool, rev int64, mode WebMCPToolsMode) {
	if len(tools) == 0 {
		if h.lastWebMCPHasTools {
			snap.WebMCPToolsChanged = true
		}
		h.lastWebMCPHasTools = false
		h.lastWebMCPDigest = ""
		return
	}

	snap.WebMCPRevision = rev
	digest := webMCPToolsDigest(tools)
	changed := !h.lastWebMCPHasTools || digest != h.lastWebMCPDigest
	h.lastWebMCPHasTools = true
	h.lastWebMCPDigest = digest

	switch mode {
	case WebMCPToolsFull:
		snap.WebMCPTools = tools
		snap.WebMCPToolsChanged = changed
	case WebMCPToolsNames:
		snap.WebMCPToolNames = extractWebMCPToolNames(tools)
		snap.WebMCPToolsChanged = changed
	case WebMCPToolsOnChange:
		if changed {
			snap.WebMCPTools = tools
			snap.WebMCPToolsChanged = true
		} else {
			snap.WebMCPToolNames = extractWebMCPToolNames(tools)
		}
	}
}

func webMCPToolsDigest(tools []computer.WebMCPTool) string {
	raw, err := json.Marshal(tools)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func extractWebMCPToolNames(tools []computer.WebMCPTool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names
}
