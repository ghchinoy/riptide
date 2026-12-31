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
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

// DriverKind identifies the execution backend for a Riptide session.
type DriverKind string

const (
	// DriverChrome uses Riptide's built-in chromedp browser engine (default).
	DriverChrome DriverKind = "chrome"
	// DriverCUA delegates desktop control to trycua/cua-driver over MCP stdio.
	DriverCUA DriverKind = "cua"
	// DriverMacOS delegates desktop control to the Swift riptide-macos-driver
	// companion app over MCP stdio.
	DriverMacOS DriverKind = "macos"
	// DriverMCP delegates desktop control to a custom MCP stdio server configured
	// via DriverCommand (--driver-cmd).
	DriverMCP DriverKind = "mcp"
)

// ParseDriverKind normalizes and validates a driver kind string.
func ParseDriverKind(raw string) (DriverKind, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(DriverChrome):
		return DriverChrome, nil
	case string(DriverCUA):
		return DriverCUA, nil
	case string(DriverMacOS):
		return DriverMacOS, nil
	case string(DriverMCP):
		return DriverMCP, nil
	default:
		return "", fmt.Errorf("invalid driver %q (expected chrome, cua, macos, or mcp)", raw)
	}
}

// ObserveOptions controls optional payloads collected during Driver.Observe.
type ObserveOptions struct {
	IncludeAXT        bool
	IncludeWebMCP     bool
	IncludeDOMSnippet bool
}

// Observation is a synchronized snapshot returned by Driver.Observe.
type Observation struct {
	CaptureID   string
	Screenshot  []byte
	Width       int
	Height      int
	Location    string // Current URL (browser) or app/window label (desktop).
	DOMSnippet  string // Optional text preview for logs and thrash detection.
	AXTreeJSON  string // Optional JSON-serialized accessibility tree.
	WebMCPTools []WebMCPTool
	WebMCPRev   int64
}

// Driver abstracts the physical observation and action backend beneath
// Riptide's Observe-Reason-Act loop, allowing Chrome (chromedp) and desktop
// backends (cua-driver, riptide-macos-driver) to share the same harness core.
type Driver interface {
	// Name returns a short backend label (e.g. "chrome", "cua", "macos").
	Name() string
	// Environment returns the Gemini ComputerUse target environment.
	Environment() genai.Environment
	// SupportsWebMCP reports whether the backend exposes document.modelContext.
	SupportsWebMCP() bool
	// Viewport returns the active logical width and height for coordinate mapping.
	Viewport() (width, height int)
	// Observe captures a synchronized screenshot and optional semantic metadata.
	Observe(ctx context.Context, opts ObserveOptions) (*Observation, error)
	// Act executes a model FunctionCall and returns its result payload.
	Act(ctx context.Context, call *genai.FunctionCall) (map[string]any, error)
	// Close releases underlying browser/subprocess resources.
	Close() error
}

// VideoRecorder is optionally implemented by Drivers that support native
// continuous MP4 capture (e.g. MCPDriver via riptide-macos-driver SCStream,
// or fallback frame pump into ffmpeg).
type VideoRecorder interface {
	StartRecording(ctx context.Context, outputPath string) error
	StopRecording(ctx context.Context) (ScreencastStats, error)
}

// ChromedpDriver wraps an initialized chromedp browser context as a Driver.
type ChromedpDriver struct {
	ctx        context.Context
	width      int
	height     int
	includeDbg bool
	closeFn    func()
	captureSeq int
}

// NewChromedpDriver wraps an initialized chromedp target context as a Driver.
func NewChromedpDriver(browserCtx context.Context, width, height int, includeWebMCPDebugging bool, closeFn func()) *ChromedpDriver {
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 1024
	}
	return &ChromedpDriver{
		ctx:        browserCtx,
		width:      width,
		height:     height,
		includeDbg: includeWebMCPDebugging,
		closeFn:    closeFn,
	}
}

func (d *ChromedpDriver) Name() string                   { return string(DriverChrome) }
func (d *ChromedpDriver) Environment() genai.Environment { return genai.EnvironmentBrowser }
func (d *ChromedpDriver) SupportsWebMCP() bool           { return true }
func (d *ChromedpDriver) Viewport() (int, int)           { return d.width, d.height }

// Context exposes the underlying chromedp target context for browser-specific
// CDP extensions (e.g., ScreencastRecorder, InvariantMonitor, debug screenshots).
func (d *ChromedpDriver) Context() context.Context { return d.ctx }

func (d *ChromedpDriver) Observe(ctx context.Context, opts ObserveOptions) (*Observation, error) {
	d.captureSeq++
	obs := &Observation{
		CaptureID: fmt.Sprintf("chrome-%d", d.captureSeq),
		Width:     d.width,
		Height:    d.height,
	}

	shotCtx, shotCancel := context.WithTimeout(d.ctx, 15*time.Second)
	buf, err := chromedp.Run(shotCtx, chromedp.CaptureScreenshot())
	shotCancel()
	if err != nil {
		return nil, fmt.Errorf("capture screenshot: %w", err)
	}
	obs.Screenshot = buf

	metaCtx, metaCancel := context.WithTimeout(d.ctx, 5*time.Second)
	if u, uErr := chromedp.Run(metaCtx, chromedp.Location()); uErr == nil {
		obs.Location = u
	}
	if opts.IncludeDOMSnippet {
		if dom, domErr := chromedp.Run(metaCtx, chromedp.Evaluate[string]("document.body ? document.body.innerText.substring(0, 500) : 'NO BODY'")); domErr == nil {
			obs.DOMSnippet = dom
		}
	}
	metaCancel()

	if opts.IncludeAXT {
		if nodes, axErr := GetAccessibilityTree(d.ctx); axErr == nil {
			if raw, mErr := json.Marshal(nodes); mErr == nil {
				obs.AXTreeJSON = string(raw)
			}
		}
	}

	if opts.IncludeWebMCP {
		if tools, rev, wErr := DiscoverWebMCPTools(d.ctx); wErr == nil {
			obs.WebMCPTools = FilterWebMCPTools(tools, d.includeDbg)
			obs.WebMCPRev = rev
		}
	}

	return obs, nil
}

func (d *ChromedpDriver) Act(_ context.Context, call *genai.FunctionCall) (map[string]any, error) {
	return Execute(d.ctx, call, d.width, d.height)
}

func (d *ChromedpDriver) Close() error {
	if d.closeFn != nil {
		d.closeFn()
	}
	return nil
}

// desktopSupportedActions enumerates the standard Gemini ENVIRONMENT_DESKTOP
// action names accepted by desktop drivers without needing Chrome's tool registry.
var desktopSupportedActions = map[string]bool{
	"click":           true,
	"left_click":      true,
	"double_click":    true,
	"triple_click":    true,
	"middle_click":    true,
	"right_click":     true,
	"mouse_down":      true,
	"mouse_up":        true,
	"move":            true,
	"hover":           true,
	"type":            true,
	"type_text":       true,
	"drag_and_drop":   true,
	"left_click_drag": true,
	"wait":            true,
	"press_key":       true,
	"press_keys":      true,
	"key_down":        true,
	"key_up":          true,
	"hotkey":          true,
	"key_combination": true,
	"scroll":          true,
	"take_screenshot": true,
}

// IsActionKnownForDriver checks whether actionName is valid for drv.
func IsActionKnownForDriver(drv Driver, actionName string) bool {
	if drv != nil && drv.Environment() == genai.EnvironmentDesktop {
		return desktopSupportedActions[actionName]
	}
	return IsToolKnown(actionName)
}
