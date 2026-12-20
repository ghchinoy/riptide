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
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

const liveWebMCPURL = "https://webmcp-live.ghc.wtf/"

// TestWebMCPLive validates Riptide's WebMCP stack end-to-end against a real
// public Chrome 159+ WebMCP Origin Trial deployment (https://webmcp-live.ghc.wtf/)
// with zero API keys and zero browser flags.
//
// Opt-in only: run with:
//
//	RIPTIDE_LIVE_WEBMCP=1 go test -v ./pkg/computer -run TestWebMCPLive
func TestWebMCPLive(t *testing.T) {
	if os.Getenv("RIPTIDE_LIVE_WEBMCP") != "1" {
		t.Skip("set RIPTIDE_LIVE_WEBMCP=1 to run live Chrome 159+ WebMCP integration test")
	}

	testCtx, testCancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer testCancel()

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WindowSize(1280, 1024),
		chromedp.NoSandbox,
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(testCtx, opts...)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.EmulateViewport(1280, 1024),
		chromedp.Navigate(liveWebMCPURL),
		chromedp.WaitReady(chromedp.CSS("body")),
	); err != nil {
		t.Fatalf("navigate %s failed: %v", liveWebMCPURL, err)
	}

	// 1. Verify Origin Trial + Permissions-Policy + document.modelContext surface.
	diag, err := DetectWebMCP(ctx)
	if err != nil {
		t.Fatalf("DetectWebMCP(%s) failed: %v", liveWebMCPURL, err)
	}
	if !diag.Available || diag.Surface != WebMCPSurfaceDocument {
		t.Fatalf("DetectWebMCP(%s) = (Available=%v, Surface=%q), want (true, %q)",
			liveWebMCPURL, diag.Available, diag.Surface, WebMCPSurfaceDocument)
	}
	if !diag.OriginTrial.Found || diag.OriginTrial.TrialName != "WebMCP" || !diag.OriginTrial.Enabled {
		t.Fatalf("DetectWebMCP(%s).OriginTrial = %+v, want Found=true TrialName=WebMCP Enabled=true",
			liveWebMCPURL, diag.OriginTrial)
	}
	if !diag.PermissionsPolicy.Checked || diag.PermissionsPolicy.Allowed == nil || !*diag.PermissionsPolicy.Allowed {
		t.Fatalf("DetectWebMCP(%s).PermissionsPolicy = %+v, want Checked=true Allowed=true",
			liveWebMCPURL, diag.PermissionsPolicy)
	}

	// 2. Discover all 17 tools and verify key annotations.
	tools, rev, err := DiscoverWebMCPTools(ctx)
	if err != nil {
		t.Fatalf("DiscoverWebMCPTools(%s) failed: %v", liveWebMCPURL, err)
	}
	if len(tools) < 17 {
		t.Fatalf("len(DiscoverWebMCPTools(%s)) = %d (rev=%d), want >= 17", liveWebMCPURL, len(tools), rev)
	}
	byName := make(map[string]WebMCPTool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	for _, required := range []string{"describe_board", "list_assets", "add_text", "filter_image", "clear_board", "delete_asset"} {
		if _, ok := byName[required]; !ok {
			t.Errorf("DiscoverWebMCPTools(%s) missing expected tool %q", liveWebMCPURL, required)
		}
	}
	if !byName["describe_board"].Annotations.ReadOnlyHint {
		t.Errorf("describe_board.Annotations.ReadOnlyHint = false, want true")
	}
	if !byName["clear_board"].Annotations.ConsequentialHint {
		t.Errorf("clear_board.Annotations.ConsequentialHint = false, want true")
	}
	if !byName["delete_asset"].Annotations.ConsequentialHint {
		t.Errorf("delete_asset.Annotations.ConsequentialHint = false, want true")
	}

	// 3. Call read-only describe_board via Chrome 159+ executeTool(toolObj, argsObj).
	descRes, err := ExecuteWebMCPTool(ctx, "describe_board", nil, WebMCPExecOptions{})
	if err != nil {
		t.Fatalf("ExecuteWebMCPTool(describe_board) failed: %v", err)
	}
	if descRes.LegacyFallbackUsed {
		t.Error("ExecuteWebMCPTool(describe_board).LegacyFallbackUsed = true, want false on Chrome 159+")
	}

	beforeShot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
	if err != nil || len(beforeShot) == 0 {
		t.Fatalf("initial CaptureScreenshot failed: err=%v len=%d", err, len(beforeShot))
	}

	// 4. Seed a zero-API-key PNG onto the board (piercing Shadow DOM on <webmcp-lab>)
	// so add_text and local ffmpeg.wasm filter_image execute against a real asset.
	seedPNGB64 := encodeTestPNGBase64(t)
	if err := seedLiveBoardWithPNG(ctx, seedPNGB64); err != nil {
		t.Fatalf("seedLiveBoardWithPNG failed: %v", err)
	}

	assetID := waitForLiveBoardAsset(t, ctx, 10*time.Second)
	t.Logf("Seeded live board with zero-key PNG asset_id=%q", assetID)

	// 5. Execute zero-key add_text tool and verify compact metadata response.
	textRes, err := ExecuteWebMCPTool(ctx, "add_text", map[string]any{
		"asset_id": assetID,
		"text":     "RIPTIDE WEBMCP",
		"position": "center",
		"size":     "large",
		"color":    "yellow",
	}, WebMCPExecOptions{})
	if err != nil {
		t.Fatalf("ExecuteWebMCPTool(add_text) failed: %v", err)
	}
	if textRes.LegacyFallbackUsed {
		t.Error("ExecuteWebMCPTool(add_text).LegacyFallbackUsed = true, want false")
	}
	textAssetID := extractAssetID(textRes.Result)
	if textAssetID == "" {
		t.Fatalf("ExecuteWebMCPTool(add_text).Result = %#v, want compact metadata with asset_id", textRes.Result)
	}

	// 6. Execute zero-key ffmpeg.wasm filter_image transform (invert).
	filterRes, err := ExecuteWebMCPTool(ctx, "filter_image", map[string]any{
		"asset_id": textAssetID,
		"filter":   "invert",
	}, WebMCPExecOptions{})
	if err != nil {
		t.Fatalf("ExecuteWebMCPTool(filter_image) failed: %v", err)
	}
	if filterAssetID := extractAssetID(filterRes.Result); filterAssetID == "" {
		t.Fatalf("ExecuteWebMCPTool(filter_image).Result = %#v, want compact metadata with asset_id", filterRes.Result)
	}

	// Verify canvas visibly changed via Riptide screenshot capture.
	afterShot, err := chromedp.Run(ctx, chromedp.CaptureScreenshot())
	if err != nil || len(afterShot) == 0 {
		t.Fatalf("post-transform CaptureScreenshot failed: err=%v len=%d", err, len(afterShot))
	}
	if bytes.Equal(beforeShot, afterShot) {
		t.Error("post-transform screenshot is byte-identical to initial empty-board screenshot")
	}

	// 7. Verify consequentialHint pre-execution safety gate blocks clear_board when SafetyHandler is nil.
	deniedRes, err := ExecuteWebMCPTool(ctx, "clear_board", nil, WebMCPExecOptions{})
	if err == nil || deniedRes == nil || !deniedRes.Denied {
		t.Fatalf("ExecuteWebMCPTool(clear_board, nil handler) = (%+v, %v), want fail-closed denial", deniedRes, err)
	}

	// 8. Verify page WebMCP diagnostics recorded external calls under "other agent".
	// Pierce Shadow DOM since <webmcp-lab> renders its diagnostics panel in shadow roots.
	deepText, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => {
		const chunks = [];
		const walk = (root) => {
			if (!root) return;
			if (root.nodeType === Node.TEXT_NODE) {
				const t = (root.textContent || '').trim();
				if (t) chunks.push(t);
				return;
			}
			if (root.shadowRoot) walk(root.shadowRoot);
			for (const child of root.childNodes || []) walk(child);
		};
		walk(document.body);
		return chunks.join(' ');
	})()`))
	if err != nil {
		t.Fatalf("Evaluate(deepText) failed: %v", err)
	}
	if !strings.Contains(strings.ToLower(deepText), "other agent") {
		t.Errorf("page diagnostics did not contain %q after external WebMCP invocations", "other agent")
	}
}

func encodeTestPNGBase64(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := range 256 {
		for x := range 256 {
			img.Set(x, y, color.RGBA{R: 30, G: 96, B: 210, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func seedLiveBoardWithPNG(ctx context.Context, pngB64 string) error {
	script := `(async (b64) => {
		const bin = atob(b64);
		const bytes = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
		const file = new File([bytes], 'riptide-seed.png', { type: 'image/png' });
		const dt = new DataTransfer();
		dt.items.add(file);

		const findFileInputs = (root, out = []) => {
			if (!root) return out;
			if (root.querySelectorAll) {
				for (const el of root.querySelectorAll('input[type="file"]')) out.push(el);
				for (const el of root.querySelectorAll('*')) {
					if (el.shadowRoot) findFileInputs(el.shadowRoot, out);
				}
			}
			return out;
		};

		const inputs = findFileInputs(document);
		if (inputs.length > 0) {
			const inp = inputs[0];
			inp.files = dt.files;
			inp.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
			inp.dispatchEvent(new Event('change', { bubbles: true, composed: true }));
			return 'file-input';
		}

		const targets = [window, document.body];
		const lab = document.querySelector('webmcp-lab');
		if (lab) {
			targets.push(lab);
			if (lab.shadowRoot) {
				for (const el of lab.shadowRoot.querySelectorAll('*')) {
					targets.push(el);
				}
			}
		}
		for (const target of targets) {
			if (!target || typeof target.dispatchEvent !== 'function') continue;
			target.dispatchEvent(new DragEvent('dragover', { bubbles: true, composed: true, cancelable: true, dataTransfer: dt }));
			target.dispatchEvent(new DragEvent('drop', { bubbles: true, composed: true, cancelable: true, dataTransfer: dt }));
		}
		return 'drop';
	})("` + pngB64 + `")`
	_, err := chromedp.Run(ctx, chromedp.Evaluate[string](script, chromedp.EvalAwaitPromise))
	return err
}

func waitForLiveBoardAsset(t *testing.T, ctx context.Context, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := ExecuteWebMCPTool(ctx, "list_assets", nil, WebMCPExecOptions{})
		if err == nil {
			if id := extractAssetID(res.Result); id != "" {
				return id
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for seeded PNG asset to appear in list_assets")
	return ""
}

func extractAssetID(v any) string {
	switch val := v.(type) {
	case string:
		var parsed any
		if err := json.Unmarshal([]byte(val), &parsed); err == nil {
			return extractAssetID(parsed)
		}
	case map[string]any:
		for _, k := range []string{"asset_id", "id"} {
			if s, ok := val[k].(string); ok && s != "" {
				return s
			}
		}
		for _, nestedKey := range []string{"asset", "selected", "assets", "items"} {
			if nested, ok := val[nestedKey]; ok {
				if id := extractAssetID(nested); id != "" {
					return id
				}
			}
		}
	case []any:
		for i := len(val) - 1; i >= 0; i-- {
			if id := extractAssetID(val[i]); id != "" {
				return id
			}
		}
	}
	return ""
}
