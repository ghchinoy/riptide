// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// See the License for the specific language governing permissions and
// limitations under the License.

package computer

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// WebMCPContextSurface identifies which DOM API surface exposes the active
// WebMCP ModelContext on the current document.
type WebMCPContextSurface string

const (
	// WebMCPSurfaceNone indicates no WebMCP modelContext was detected.
	WebMCPSurfaceNone WebMCPContextSurface = ""
	// WebMCPSurfaceDocument is the Chrome 159+ Origin Trial surface (document.modelContext).
	WebMCPSurfaceDocument WebMCPContextSurface = "document.modelContext"
	// WebMCPSurfaceNavigator is the forward-compatible fallback surface (navigator.modelContext).
	WebMCPSurfaceNavigator WebMCPContextSurface = "navigator.modelContext"
)

const (
	webMCPProbeTimeout     = 5 * time.Second
	webMCPDiscoveryTimeout = 10 * time.Second
	webMCPWaitReadyMs      = 3000
	webMCPEventRingCap     = 32
)

// WebMCPAnnotations captures the four WebMCP tool behavior annotations.
type WebMCPAnnotations struct {
	ReadOnlyHint         bool `json:"readOnlyHint,omitempty"`
	ConsequentialHint    bool `json:"consequentialHint,omitempty"`
	UntrustedContentHint bool `json:"untrustedContentHint,omitempty"`
	Debugging            bool `json:"debugging,omitempty"`
}

// WebMCPTool describes a structured tool discovered from modelContext.getTools().
type WebMCPTool struct {
	Name         string            `json:"name"`
	Title        string            `json:"title,omitempty"`
	Description  string            `json:"description,omitempty"`
	InputSchema  map[string]any    `json:"inputSchema,omitempty"`
	OutputSchema map[string]any    `json:"outputSchema,omitempty"`
	Annotations  WebMCPAnnotations `json:"annotations"`
}

// WebMCPOriginTrialToken summarizes a single parsed Origin Trial token returned
// by CDP Page.getOriginTrials.
type WebMCPOriginTrialToken struct {
	Status          string `json:"status"`
	Origin          string `json:"origin,omitempty"`
	ExpiryTime      string `json:"expiryTime,omitempty"`
	IsThirdParty    bool   `json:"isThirdParty,omitempty"`
	MatchSubDomains bool   `json:"matchSubDomains,omitempty"`
}

// WebMCPOriginTrialInfo captures CDP Page.getOriginTrials diagnostics for the
// "WebMCP" Origin Trial on the top frame.
type WebMCPOriginTrialInfo struct {
	Found     bool                     `json:"found"`
	TrialName string                   `json:"trialName,omitempty"`
	Status    string                   `json:"status,omitempty"`
	Enabled   bool                     `json:"enabled"`
	Tokens    []WebMCPOriginTrialToken `json:"tokens,omitempty"`
	Error     string                   `json:"error,omitempty"`
}

// WebMCPPermissionsPolicy records whether Permissions-Policy ("tools") permits
// WebMCP tool exposure on the current document.
type WebMCPPermissionsPolicy struct {
	Checked bool   `json:"checked"`
	Allowed *bool  `json:"allowed,omitempty"`
	Source  string `json:"source,omitempty"`
}

// WebMCPEvent records a single WebMCP lifecycle event captured by the
// page-side listener (toolchange, toolactivated, or toolcancel).
type WebMCPEvent struct {
	Type      string `json:"type"`
	ToolName  string `json:"toolName,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Revision  int64  `json:"revision"`
}

// WebMCPDiagnostics aggregates surface detection, Permissions-Policy state,
// CDP Origin Trial status, and lifecycle event tracking for the active page.
type WebMCPDiagnostics struct {
	Available            bool                    `json:"available"`
	Surface              WebMCPContextSurface    `json:"surface,omitempty"`
	URL                  string                  `json:"url,omitempty"`
	HasWaitForToolsUntil bool                    `json:"hasWaitForToolsUntil"`
	PermissionsPolicy    WebMCPPermissionsPolicy `json:"permissionsPolicy"`
	OriginTrial          WebMCPOriginTrialInfo   `json:"originTrial"`
	Revision             int64                   `json:"revision"`
	RecentEvents         []WebMCPEvent           `json:"recentEvents,omitempty"`
}

// webMCPJSProbeResult mirrors the JSON object returned by webMCPProbeScript.
type webMCPJSProbeResult struct {
	Available            bool          `json:"available"`
	Surface              string        `json:"surface"`
	URL                  string        `json:"url"`
	HasWaitForToolsUntil bool          `json:"hasWaitForToolsUntil"`
	PolicyChecked        bool          `json:"policyChecked"`
	PolicyAllowed        *bool         `json:"policyAllowed"`
	PolicySource         string        `json:"policySource"`
	Revision             int64         `json:"revision"`
	RecentEvents         []WebMCPEvent `json:"recentEvents"`
}

// webMCPJSDiscoveryResult mirrors the JSON object returned by webMCPDiscoverScript.
type webMCPJSDiscoveryResult struct {
	Available    bool          `json:"available"`
	Surface      string        `json:"surface"`
	Revision     int64         `json:"revision"`
	RecentEvents []WebMCPEvent `json:"recentEvents"`
	Tools        []WebMCPTool  `json:"tools"`
}

// webMCPHookHelperJS defines idempotent JS helpers for resolving the active
// ModelContext surface and installing a single listener set for toolchange,
// toolactivated, and toolcancel events without duplicating handlers across calls.
const webMCPHookHelperJS = `
const RING_CAP = 32;
function resolveModelContext() {
	if (typeof document !== 'undefined' && document.modelContext && typeof document.modelContext === 'object') {
		return { ctx: document.modelContext, surface: 'document.modelContext' };
	}
	if (typeof navigator !== 'undefined' && navigator.modelContext && typeof navigator.modelContext === 'object') {
		return { ctx: navigator.modelContext, surface: 'navigator.modelContext' };
	}
	return { ctx: null, surface: '' };
}
function ensureHook(mc) {
	if (!mc) {
		return { revision: 0, events: [] };
	}
	let state = window.__riptideWebMCP;
	if (!state || state.target !== mc) {
		state = {
			target: mc,
			installed: false,
			revision: 0,
			events: []
		};
		window.__riptideWebMCP = state;
	}
	if (!state.installed && typeof mc.addEventListener === 'function') {
		const record = (type) => (ev) => {
			if (type === 'toolchange') {
				state.revision += 1;
			}
			const toolName = (ev && (ev.toolName || (ev.tool && ev.tool.name) || (ev.detail && (ev.detail.toolName || ev.detail.name)))) || '';
			state.events.push({
				type,
				toolName: String(toolName || ''),
				timestamp: Date.now(),
				revision: state.revision
			});
			if (state.events.length > RING_CAP) {
				state.events.splice(0, state.events.length - RING_CAP);
			}
		};
		mc.addEventListener('toolchange', record('toolchange'));
		mc.addEventListener('toolactivated', record('toolactivated'));
		mc.addEventListener('toolcancel', record('toolcancel'));
		state.installed = true;
	}
	return state;
}
`

// webMCPProbeScript probes the active ModelContext surface, Permissions-Policy
// DOM APIs, readiness helper presence, and installs the idempotent event hook.
const webMCPProbeScript = `(function() {` + webMCPHookHelperJS + `
	const { ctx, surface } = resolveModelContext();
	const state = ensureHook(ctx);
	const hasWait = Boolean(
		(ctx && typeof ctx.waitForToolsUntil === 'function') ||
		(typeof document !== 'undefined' && typeof document.waitForToolsUntil === 'function') ||
		(typeof window !== 'undefined' && typeof window.waitForToolsUntil === 'function')
	);

	let policyChecked = false;
	let policyAllowed = null;
	let policySource = 'unavailable';
	try {
		if (document.permissionsPolicy && typeof document.permissionsPolicy.allowsFeature === 'function') {
			const features = typeof document.permissionsPolicy.features === 'function' ? document.permissionsPolicy.features() : [];
			if (!Array.isArray(features) || features.length === 0 || features.includes('tools')) {
				policyAllowed = Boolean(document.permissionsPolicy.allowsFeature('tools'));
				policyChecked = true;
				policySource = 'document.permissionsPolicy';
			}
		} else if (document.featurePolicy && typeof document.featurePolicy.allowsFeature === 'function') {
			const features = typeof document.featurePolicy.features === 'function' ? document.featurePolicy.features() : [];
			if (!Array.isArray(features) || features.length === 0 || features.includes('tools')) {
				policyAllowed = Boolean(document.featurePolicy.allowsFeature('tools'));
				policyChecked = true;
				policySource = 'document.featurePolicy';
			}
		}
	} catch (_) {
		// Permissions-Policy JS API unavailable or threw; CDP check may still populate it.
	}

	return {
		available: Boolean(ctx),
		surface,
		url: String(window.location ? window.location.href : ''),
		hasWaitForToolsUntil: hasWait,
		policyChecked,
		policyAllowed,
		policySource,
		revision: state.revision,
		recentEvents: state.events.slice()
	};
})()`

// webMCPDiscoverScript awaits waitForToolsUntil (bounded), ensures the event
// hook is attached, calls getTools(), and normalizes each tool into plain JSON.
var webMCPDiscoverScript = fmt.Sprintf(`(async function() {`+webMCPHookHelperJS+`
	const { ctx, surface } = resolveModelContext();
	if (!ctx) {
		return { available: false, surface: '', revision: 0, recentEvents: [], tools: [] };
	}
	const state = ensureHook(ctx);

	const waitFn =
		(typeof ctx.waitForToolsUntil === 'function' && ctx.waitForToolsUntil.bind(ctx)) ||
		(typeof document !== 'undefined' && typeof document.waitForToolsUntil === 'function' && document.waitForToolsUntil.bind(document)) ||
		(typeof window !== 'undefined' && typeof window.waitForToolsUntil === 'function' && window.waitForToolsUntil.bind(window)) ||
		null;

	if (waitFn) {
		try {
			const ready = waitFn();
			if (ready && typeof ready.then === 'function') {
				await Promise.race([
					ready,
					new Promise((resolve) => setTimeout(resolve, %d))
				]);
			}
		} catch (_) {
			// Best-effort readiness wait; continue to snapshot available tools.
		}
	}

	let rawTools = [];
	if (typeof ctx.getTools === 'function') {
		const res = await Promise.resolve(ctx.getTools());
		if (Array.isArray(res)) {
			rawTools = res;
		} else if (res && typeof res[Symbol.iterator] === 'function') {
			rawTools = Array.from(res);
		}
	}

	function cloneObject(v) {
		if (!v || typeof v !== 'object') {
			return undefined;
		}
		try {
			return JSON.parse(JSON.stringify(v));
		} catch (_) {
			return undefined;
		}
	}

	const tools = rawTools.map((t) => {
		const ann = (t && t.annotations && typeof t.annotations === 'object') ? t.annotations : {};
		return {
			name: String((t && t.name) || ''),
			title: String((t && t.title) || ''),
			description: String((t && t.description) || ''),
			inputSchema: cloneObject(t && t.inputSchema),
			outputSchema: cloneObject(t && t.outputSchema),
			annotations: {
				readOnlyHint: Boolean(ann.readOnlyHint),
				consequentialHint: Boolean(ann.consequentialHint),
				untrustedContentHint: Boolean(ann.untrustedContentHint),
				debugging: Boolean(ann.debugging)
			}
		};
	}).filter((t) => t.name !== '');

	return {
		available: true,
		surface,
		revision: state.revision,
		recentEvents: state.events.slice(),
		tools
	};
})()`, webMCPWaitReadyMs)

// webMCPStateScript reads the current revision counter and recent lifecycle
// events from the installed page-side hook without mutating anything.
const webMCPStateScript = `(function() {` + webMCPHookHelperJS + `
	const { ctx } = resolveModelContext();
	const state = ensureHook(ctx);
	return {
		revision: state.revision,
		recentEvents: state.events.slice()
	};
})()`

// DetectWebMCP probes the active browser tab for WebMCP availability,
// Permissions-Policy ("tools") state, CDP Page.getOriginTrials status for the
// "WebMCP" trial, and installs idempotent lifecycle event listeners.
//
// Each chromedp call runs inside an isolated child timeout context so parent
// browser session contexts are never canceled.
func DetectWebMCP(ctx context.Context) (*WebMCPDiagnostics, error) {
	probeCtx, probeCancel := context.WithTimeout(ctx, webMCPProbeTimeout)
	defer probeCancel()

	jsRes, err := chromedp.Run(probeCtx, chromedp.Evaluate[webMCPJSProbeResult](webMCPProbeScript))
	if err != nil {
		return nil, fmt.Errorf("probe WebMCP surface: %w", err)
	}

	diag := &WebMCPDiagnostics{
		Available:            jsRes.Available,
		Surface:              WebMCPContextSurface(jsRes.Surface),
		URL:                  jsRes.URL,
		HasWaitForToolsUntil: jsRes.HasWaitForToolsUntil,
		PermissionsPolicy: WebMCPPermissionsPolicy{
			Checked: jsRes.PolicyChecked,
			Allowed: jsRes.PolicyAllowed,
			Source:  jsRes.PolicySource,
		},
		Revision:     jsRes.Revision,
		RecentEvents: jsRes.RecentEvents,
	}

	// Query top-frame CDP diagnostics (Origin Trials + Permissions Policy).
	// Errors here are non-fatal so older Chromium builds or frames without
	// trials still return clean JS diagnostics without crashing.
	frameID, frameErr := topFrameID(ctx)
	if frameErr != nil {
		diag.OriginTrial.Error = frameErr.Error()
		return diag, nil
	}

	diag.OriginTrial = inspectWebMCPOriginTrial(ctx, frameID)

	if cdpPolicy, ok := inspectToolsPermissionsPolicyCDP(ctx, frameID); ok {
		diag.PermissionsPolicy = cdpPolicy
	}

	return diag, nil
}

// DiscoverWebMCPTools waits for page tool readiness (if waitForToolsUntil is
// exposed), installs the idempotent lifecycle event hook, and enumerates all
// WebMCP tools registered on the active document.
//
// Returns the discovered tool slice and the current monotonic toolchange
// revision counter. When WebMCP is absent on the page, returns (nil, 0, nil).
func DiscoverWebMCPTools(ctx context.Context) ([]WebMCPTool, int64, error) {
	discCtx, discCancel := context.WithTimeout(ctx, webMCPDiscoveryTimeout)
	defer discCancel()

	res, err := chromedp.Run(discCtx, chromedp.Evaluate[webMCPJSDiscoveryResult](webMCPDiscoverScript, chromedp.EvalAwaitPromise))
	if err != nil {
		return nil, 0, fmt.Errorf("discover WebMCP tools: %w", err)
	}
	if !res.Available {
		return nil, 0, nil
	}
	return res.Tools, res.Revision, nil
}

// WebMCPState reads the current toolchange revision counter and recent
// lifecycle events (toolchange, toolactivated, toolcancel) captured by the
// page-side listener.
func WebMCPState(ctx context.Context) (int64, []WebMCPEvent, error) {
	stateCtx, stateCancel := context.WithTimeout(ctx, webMCPProbeTimeout)
	defer stateCancel()

	type stateResult struct {
		Revision     int64         `json:"revision"`
		RecentEvents []WebMCPEvent `json:"recentEvents"`
	}
	res, err := chromedp.Run(stateCtx, chromedp.Evaluate[stateResult](webMCPStateScript))
	if err != nil {
		return 0, nil, fmt.Errorf("read WebMCP event state: %w", err)
	}
	return res.Revision, res.RecentEvents, nil
}

// topFrameID retrieves the top-level cdp.FrameID using an isolated child timeout.
func topFrameID(ctx context.Context) (cdp.FrameID, error) {
	frameCtx, cancel := context.WithTimeout(ctx, webMCPProbeTimeout)
	defer cancel()

	res, err := chromedp.Call(frameCtx, page.GetFrameTree, cdp.Empty{})
	if err != nil {
		return "", fmt.Errorf("Page.getFrameTree: %w", err)
	}
	if res.FrameTree == nil || res.FrameTree.Frame == nil || res.FrameTree.Frame.ID == "" {
		return "", fmt.Errorf("Page.getFrameTree returned empty top frame")
	}
	return res.FrameTree.Frame.ID, nil
}

// inspectWebMCPOriginTrial queries CDP Page.getOriginTrials on frameID and
// extracts status/token metadata for trialName == "WebMCP".
func inspectWebMCPOriginTrial(ctx context.Context, frameID cdp.FrameID) WebMCPOriginTrialInfo {
	otCtx, cancel := context.WithTimeout(ctx, webMCPProbeTimeout)
	defer cancel()

	res, err := chromedp.Call(otCtx, page.GetOriginTrials, page.GetOriginTrialsParams{
		FrameID: frameID,
	})
	if err != nil {
		return WebMCPOriginTrialInfo{
			Error: fmt.Sprintf("Page.getOriginTrials unavailable: %v", err),
		}
	}
	return extractWebMCPOriginTrial(res.OriginTrials)
}

// extractWebMCPOriginTrial filters a slice of CDP OriginTrial entries for the
// "WebMCP" trial and formats its token metadata.
func extractWebMCPOriginTrial(trials []*cdp.OriginTrial) WebMCPOriginTrialInfo {
	for _, trial := range trials {
		if trial == nil || trial.TrialName != "WebMCP" {
			continue
		}
		info := WebMCPOriginTrialInfo{
			Found:     true,
			TrialName: trial.TrialName,
			Status:    string(trial.Status),
			Enabled:   trial.Status == cdp.OriginTrialStatusEnabled,
		}
		for _, tok := range trial.TokensWithStatus {
			if tok == nil {
				continue
			}
			entry := WebMCPOriginTrialToken{
				Status: string(tok.Status),
			}
			if tok.ParsedToken != nil {
				entry.Origin = tok.ParsedToken.Origin
				entry.IsThirdParty = tok.ParsedToken.IsThirdParty
				entry.MatchSubDomains = tok.ParsedToken.MatchSubDomains
				if sec := tok.ParsedToken.ExpiryTime.Float64(); sec > 0 && !math.IsNaN(sec) && !math.IsInf(sec, 0) {
					entry.ExpiryTime = time.Unix(int64(sec), 0).UTC().Format(time.RFC3339)
				}
			}
			info.Tokens = append(info.Tokens, entry)
		}
		return info
	}
	return WebMCPOriginTrialInfo{Found: false}
}

// inspectToolsPermissionsPolicyCDP checks CDP Page.getPermissionsPolicyState
// for the "tools" feature on frameID. Returns (policy, true) only when the
// "tools" feature is reported by the browser.
func inspectToolsPermissionsPolicyCDP(ctx context.Context, frameID cdp.FrameID) (WebMCPPermissionsPolicy, bool) {
	ppCtx, cancel := context.WithTimeout(ctx, webMCPProbeTimeout)
	defer cancel()

	res, err := chromedp.Call(ppCtx, page.GetPermissionsPolicyState, page.GetPermissionsPolicyStateParams{
		FrameID: frameID,
	})
	if err != nil {
		return WebMCPPermissionsPolicy{}, false
	}
	for _, st := range res.States {
		if st == nil || string(st.Feature) != "tools" {
			continue
		}
		allowed := st.Allowed
		return WebMCPPermissionsPolicy{
			Checked: true,
			Allowed: &allowed,
			Source:  "cdp:Page.getPermissionsPolicyState",
		}, true
	}
	return WebMCPPermissionsPolicy{}, false
}
