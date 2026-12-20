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
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

func TestExtractWebMCPOriginTrial(t *testing.T) {
	expirySec := float64(time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC).Unix())

	tests := []struct {
		name        string
		trials      []*cdp.OriginTrial
		wantFound   bool
		wantEnabled bool
		wantTokens  int
		wantExpiry  string
	}{
		{
			name:      "empty_trials",
			trials:    nil,
			wantFound: false,
		},
		{
			name: "other_trial_only",
			trials: []*cdp.OriginTrial{
				{TrialName: "SomeOtherTrial", Status: cdp.OriginTrialStatusEnabled},
			},
			wantFound: false,
		},
		{
			name: "webmcp_enabled_with_token",
			trials: []*cdp.OriginTrial{
				{
					TrialName: "WebMCP",
					Status:    cdp.OriginTrialStatusEnabled,
					TokensWithStatus: []*cdp.OriginTrialTokenWithStatus{
						{
							Status: cdp.OriginTrialTokenStatusSuccess,
							ParsedToken: &cdp.OriginTrialToken{
								Origin:          "https://webmcp-live.ghc.wtf",
								TrialName:       "WebMCP",
								ExpiryTime:      cdp.TimeSinceEpoch(expirySec),
								MatchSubDomains: false,
								IsThirdParty:    false,
							},
						},
					},
				},
			},
			wantFound:   true,
			wantEnabled: true,
			wantTokens:  1,
			wantExpiry:  "2027-03-01T00:00:00Z",
		},
		{
			name: "webmcp_disabled_status",
			trials: []*cdp.OriginTrial{
				{
					TrialName: "WebMCP",
					Status:    cdp.OriginTrialStatusValidTokenNotProvided,
				},
			},
			wantFound:   true,
			wantEnabled: false,
			wantTokens:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := extractWebMCPOriginTrial(tc.trials)
			if got.Found != tc.wantFound {
				t.Errorf("extractWebMCPOriginTrial(%s).Found = %v, want %v", tc.name, got.Found, tc.wantFound)
			}
			if got.Enabled != tc.wantEnabled {
				t.Errorf("extractWebMCPOriginTrial(%s).Enabled = %v, want %v", tc.name, got.Enabled, tc.wantEnabled)
			}
			if len(got.Tokens) != tc.wantTokens {
				t.Fatalf("len(extractWebMCPOriginTrial(%s).Tokens) = %d, want %d", tc.name, len(got.Tokens), tc.wantTokens)
			}
			if tc.wantExpiry != "" && got.Tokens[0].ExpiryTime != tc.wantExpiry {
				t.Errorf("extractWebMCPOriginTrial(%s).Tokens[0].ExpiryTime = %q, want %q", tc.name, got.Tokens[0].ExpiryTime, tc.wantExpiry)
			}
		})
	}
}

func TestWebMCP_DetectionAndDiscoveryFixtures(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/doc":
			w.Header().Set("Permissions-Policy", "tools=(self)")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body>
<script>
const target = new EventTarget();
let tools = [];
let readyResolved = false;
const readyPromise = new Promise((resolve) => {
	setTimeout(() => {
		tools = [
			{
				name: "list_assets",
				title: "List Assets",
				description: "List assets on the board",
				inputSchema: { type: "object", properties: {} },
				outputSchema: { type: "object", properties: { count: { type: "integer" } } },
				annotations: { readOnlyHint: true }
			},
			{
				name: "clear_board",
				title: "Clear Board",
				description: "Delete all assets",
				inputSchema: { type: "object", properties: { confirm: { type: "boolean" } } },
				outputSchema: { type: "object", properties: { cleared: { type: "boolean" } } },
				annotations: { consequentialHint: true }
			},
			{
				name: "fetch_note",
				title: "Fetch Note",
				description: "Fetch external note",
				inputSchema: { type: "object", properties: { id: { type: "string" } } },
				outputSchema: { type: "object", properties: { text: { type: "string" } } },
				annotations: { untrustedContentHint: true, debugging: true }
			}
		];
		readyResolved = true;
		resolve();
	}, 150);
});
const mc = {
	addEventListener: target.addEventListener.bind(target),
	removeEventListener: target.removeEventListener.bind(target),
	dispatchEvent: target.dispatchEvent.bind(target),
	waitForToolsUntil: () => readyPromise,
	getTools: () => tools.slice()
};
Object.defineProperty(document, 'modelContext', { value: mc, configurable: true });
window.__fireEvents = () => {
	const tc = new CustomEvent('toolchange', { detail: { toolName: 'add_text' } });
	const ta = new CustomEvent('toolactivated', { detail: { toolName: 'list_assets' } });
	const tcan = new CustomEvent('toolcancel', { detail: { toolName: 'clear_board' } });
	mc.dispatchEvent(tc);
	mc.dispatchEvent(ta);
	mc.dispatchEvent(tcan);
};
window.__fireBurst = (n) => {
	for (let i = 0; i < n; i++) {
		mc.dispatchEvent(new CustomEvent('toolchange', { detail: { toolName: 't_' + i } }));
	}
};
</script>
<h1>WebMCP Document Fixture</h1>
</body></html>`)

		case "/nav":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body>
<script>
const mc = {
	getTools: async () => [{
		name: "nav_ping",
		title: "Navigator Ping",
		description: "Fallback surface tool",
		inputSchema: { type: "object" },
		outputSchema: { type: "object" },
		annotations: { readOnlyHint: true }
	}]
};
Object.defineProperty(navigator, 'modelContext', { value: mc, configurable: true });
</script>
<h1>WebMCP Navigator Fallback Fixture</h1>
</body></html>`)

		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<!DOCTYPE html><html><body><h1>Plain Page</h1></body></html>`)
		}
	}))
	defer ts.Close()

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.WindowSize(1280, 1024), chromedp.NoSandbox)
	allocCtx, allocCancel := chromedp.NewExecAllocator(t.Context(), opts...)
	defer allocCancel()

	t.Run("document_modelContext_and_idempotent_hooks", func(t *testing.T) {
		ctx, cancel := chromedp.NewContext(allocCtx)
		defer cancel()

		if err := chromedp.Do(ctx, chromedp.Navigate(ts.URL+"/doc"), chromedp.WaitReady(chromedp.CSS("body"))); err != nil {
			t.Fatalf("chromedp.Navigate(%q) failed: %v", ts.URL+"/doc", err)
		}

		// Probe twice to verify idempotent listener installation.
		diag1, err := DetectWebMCP(ctx)
		if err != nil {
			t.Fatalf("DetectWebMCP(%q) #1 returned error: %v", ts.URL+"/doc", err)
		}
		if !diag1.Available || diag1.Surface != WebMCPSurfaceDocument {
			t.Fatalf("DetectWebMCP(%q) = (Available=%v, Surface=%q), want (true, %q)", ts.URL+"/doc", diag1.Available, diag1.Surface, WebMCPSurfaceDocument)
		}
		if !diag1.HasWaitForToolsUntil {
			t.Errorf("DetectWebMCP(%q).HasWaitForToolsUntil = false, want true", ts.URL+"/doc")
		}
		if diag1.OriginTrial.Error != "" {
			t.Errorf("DetectWebMCP(%q).OriginTrial.Error = %q, want empty", ts.URL+"/doc", diag1.OriginTrial.Error)
		}

		if _, err := DetectWebMCP(ctx); err != nil {
			t.Fatalf("DetectWebMCP(%q) #2 returned error: %v", ts.URL+"/doc", err)
		}

		// Discover tools — must await the 150ms waitForToolsUntil promise.
		tools, rev, err := DiscoverWebMCPTools(ctx)
		if err != nil {
			t.Fatalf("DiscoverWebMCPTools(%q) returned error: %v", ts.URL+"/doc", err)
		}
		if rev != 0 {
			t.Errorf("DiscoverWebMCPTools(%q) initial rev = %d, want 0", ts.URL+"/doc", rev)
		}
		if len(tools) != 3 {
			t.Fatalf("len(DiscoverWebMCPTools(%q)) = %d, want 3", ts.URL+"/doc", len(tools))
		}

		byName := make(map[string]WebMCPTool, len(tools))
		for _, tool := range tools {
			byName[tool.Name] = tool
		}
		if !byName["list_assets"].Annotations.ReadOnlyHint || byName["list_assets"].OutputSchema == nil {
			t.Errorf("DiscoverWebMCPTools(%q)[list_assets] = %+v, want readOnlyHint=true and non-nil outputSchema", ts.URL+"/doc", byName["list_assets"])
		}
		if !byName["clear_board"].Annotations.ConsequentialHint {
			t.Errorf("DiscoverWebMCPTools(%q)[clear_board].Annotations.ConsequentialHint = false, want true", ts.URL+"/doc")
		}
		if !byName["fetch_note"].Annotations.UntrustedContentHint || !byName["fetch_note"].Annotations.Debugging {
			t.Errorf("DiscoverWebMCPTools(%q)[fetch_note].Annotations = %+v, want untrustedContentHint=true and debugging=true", ts.URL+"/doc", byName["fetch_note"].Annotations)
		}

		// Fire one of each lifecycle event; because hooks are idempotent across
		// multiple DetectWebMCP + DiscoverWebMCPTools calls, revision must be 1
		// and exactly 3 events must be captured.
		if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](`window.__fireEvents()`)); err != nil {
			t.Fatalf("Evaluate(window.__fireEvents()) failed: %v", err)
		}
		gotRev, gotEvents, err := WebMCPState(ctx)
		if err != nil {
			t.Fatalf("WebMCPState(%q) returned error: %v", ts.URL+"/doc", err)
		}
		if gotRev != 1 {
			t.Errorf("WebMCPState(%q) revision after 1 toolchange = %d, want 1 (duplicate listeners?)", ts.URL+"/doc", gotRev)
		}
		if len(gotEvents) != 3 {
			t.Fatalf("len(WebMCPState(%q) events) = %d, want 3", ts.URL+"/doc", len(gotEvents))
		}
		if gotEvents[0].Type != "toolchange" || gotEvents[1].Type != "toolactivated" || gotEvents[2].Type != "toolcancel" {
			t.Errorf("WebMCPState(%q) event types = [%q, %q, %q], want [toolchange, toolactivated, toolcancel]",
				ts.URL+"/doc", gotEvents[0].Type, gotEvents[1].Type, gotEvents[2].Type)
		}

		// Verify ring buffer cap (32) holds under event bursts.
		if _, err := chromedp.Run(ctx, chromedp.Evaluate[any](`window.__fireBurst(40)`)); err != nil {
			t.Fatalf("Evaluate(window.__fireBurst(40)) failed: %v", err)
		}
		gotRev, gotEvents, err = WebMCPState(ctx)
		if err != nil {
			t.Fatalf("WebMCPState(%q) after burst returned error: %v", ts.URL+"/doc", err)
		}
		if gotRev != 41 {
			t.Errorf("WebMCPState(%q) revision after burst = %d, want 41", ts.URL+"/doc", gotRev)
		}
		if len(gotEvents) != webMCPEventRingCap {
			t.Errorf("len(WebMCPState(%q) events after burst) = %d, want %d", ts.URL+"/doc", len(gotEvents), webMCPEventRingCap)
		}
	})

	t.Run("navigator_modelContext_fallback", func(t *testing.T) {
		ctx, cancel := chromedp.NewContext(allocCtx)
		defer cancel()

		if err := chromedp.Do(ctx, chromedp.Navigate(ts.URL+"/nav"), chromedp.WaitReady(chromedp.CSS("body"))); err != nil {
			t.Fatalf("chromedp.Navigate(%q) failed: %v", ts.URL+"/nav", err)
		}

		diag, err := DetectWebMCP(ctx)
		if err != nil {
			t.Fatalf("DetectWebMCP(%q) returned error: %v", ts.URL+"/nav", err)
		}
		if !diag.Available || diag.Surface != WebMCPSurfaceNavigator {
			t.Fatalf("DetectWebMCP(%q) = (Available=%v, Surface=%q), want (true, %q)", ts.URL+"/nav", diag.Available, diag.Surface, WebMCPSurfaceNavigator)
		}

		tools, _, err := DiscoverWebMCPTools(ctx)
		if err != nil {
			t.Fatalf("DiscoverWebMCPTools(%q) returned error: %v", ts.URL+"/nav", err)
		}
		if len(tools) != 1 || tools[0].Name != "nav_ping" {
			t.Errorf("DiscoverWebMCPTools(%q) = %+v, want 1 tool named %q", ts.URL+"/nav", tools, "nav_ping")
		}
	})

	t.Run("plain_page_without_webmcp", func(t *testing.T) {
		ctx, cancel := chromedp.NewContext(allocCtx)
		defer cancel()

		if err := chromedp.Do(ctx, chromedp.Navigate(ts.URL+"/plain"), chromedp.WaitReady(chromedp.CSS("body"))); err != nil {
			t.Fatalf("chromedp.Navigate(%q) failed: %v", ts.URL+"/plain", err)
		}

		diag, err := DetectWebMCP(ctx)
		if err != nil {
			t.Fatalf("DetectWebMCP(%q) returned error: %v", ts.URL+"/plain", err)
		}
		if diag.Available || diag.Surface != WebMCPSurfaceNone {
			t.Errorf("DetectWebMCP(%q) = (Available=%v, Surface=%q), want (false, %q)", ts.URL+"/plain", diag.Available, diag.Surface, WebMCPSurfaceNone)
		}
		if diag.OriginTrial.Found {
			t.Errorf("DetectWebMCP(%q).OriginTrial.Found = true, want false", ts.URL+"/plain")
		}

		tools, rev, err := DiscoverWebMCPTools(ctx)
		if err != nil {
			t.Fatalf("DiscoverWebMCPTools(%q) returned error: %v", ts.URL+"/plain", err)
		}
		if len(tools) != 0 || rev != 0 {
			t.Errorf("DiscoverWebMCPTools(%q) = (%d tools, rev=%d), want (0, 0)", ts.URL+"/plain", len(tools), rev)
		}
	})
}
