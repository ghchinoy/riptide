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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

func TestGetDragCoords_AllSchemas(t *testing.T) {
	cases := []struct {
		name               string
		args               map[string]any
		x1, y1, x2, y2     float64
		wantErr            bool
	}{
		{
			name: "gemini_start_end_schema",
			args: map[string]any{"start_x": 400.0, "start_y": 500.0, "end_x": 500.0, "end_y": 600.0},
			x1:   400, y1: 500, x2: 500, y2: 600,
		},
		{
			name: "legacy_x_y_destination_schema",
			args: map[string]any{"x": 100.0, "y": 200.0, "destination_x": 300.0, "destination_y": 400.0},
			x1:   100, y1: 200, x2: 300, y2: 400,
		},
		{
			name: "coordinate_and_end_coordinate",
			args: map[string]any{"start_coordinate": []any{250.0, 250.0}, "end_coordinate": []any{750.0, 750.0}},
			x1:   250, y1: 250, x2: 750, y2: 750,
		},
		{
			name: "from_to_maps",
			args: map[string]any{
				"from": map[string]any{"x": 100.0, "y": 100.0},
				"to":   map[string]any{"x": 900.0, "y": 900.0},
			},
			x1: 100, y1: 100, x2: 900, y2: 900,
		},
		{
			name:    "missing_start",
			args:    map[string]any{"end_x": 500.0, "end_y": 600.0},
			wantErr: true,
		},
		{
			name:    "missing_end",
			args:    map[string]any{"start_x": 400.0, "start_y": 500.0},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x1, y1, x2, y2, err := getDragCoords(tc.args, 1000, 1000)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got (%f,%f)->(%f,%f)", x1, y1, x2, y2)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if x1 != tc.x1 || y1 != tc.y1 || x2 != tc.x2 || y2 != tc.y2 {
				t.Errorf("got (%f,%f)->(%f,%f), want (%f,%f)->(%f,%f)", x1, y1, x2, y2, tc.x1, tc.y1, tc.x2, tc.y2)
			}
		})
	}
}

func TestSelectOptionSkillRegistered(t *testing.T) {
	found := false
	for _, d := range GetCustomSkillDeclarations() {
		if d.Name == "select_option" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("select_option declaration missing from GetCustomSkillDeclarations()")
	}
	if !IsToolKnown("select_option") {
		t.Fatal("IsToolKnown(select_option) = false")
	}
}

func TestSelectFocusAndSelectOption_ChromeIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body style="margin:0;padding:16px;font-family:sans-serif;">
  <div style="display:flex;align-items:center;gap:12px;">
    <label for="strategy">Strategy:</label>
    <select id="strategy" style="width:200px;height:32px;" onchange="document.getElementById('status').innerText='SELECTED:' + this.value">
      <option value="dagre">Hierarchical (Dagre)</option>
      <option value="force">Organic (D3-Force)</option>
      <option value="tree">Tree (D3-Hierarchy)</option>
    </select>
    <label><input id="autofit" type="checkbox" checked> Auto-Fit</label>
  </div>
  <p id="status">SELECTED:dagre</p>
  <div id="shadow-host"></div>
  <script>
    const host = document.getElementById('shadow-host');
    const sr = host.attachShadow({mode: 'open'});
    sr.innerHTML = '<label for="theme">Theme:</label><select id="theme"><option value="light">Light Mode</option><option value="dark">Dark Mode</option></select><span id="s-status">light</span>';
    sr.getElementById('theme').addEventListener('change', (e) => {
      sr.getElementById('s-status').textContent = e.target.value;
    });
  </script>
</body></html>`)
	}))
	defer srv.Close()

	allocOpts := managedChromeExecAllocatorOptions("RiptideSelectTest", false)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()

	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	if err := chromedp.Do(browserCtx, chromedp.EmulateViewport(1280, 1024), chromedp.Navigate(srv.URL)); err != nil {
		t.Fatalf("navigate failed: %v", err)
	}

	// 1. Clicking directly on <select> must NOT steal focus to the adjacent checkbox.
	rect, err := chromedp.Run(browserCtx, chromedp.Evaluate[[]float64](`(() => {
		const r = document.getElementById('strategy').getBoundingClientRect();
		return [(r.left + r.width/2) / 1280 * 1000, (r.top + r.height/2) / 1024 * 1000];
	})()`))
	if err != nil || len(rect) != 2 {
		t.Fatalf("failed to measure select rect: %v", err)
	}
	if _, err := Execute(browserCtx, &genai.FunctionCall{
		Name: "click",
		Args: map[string]any{"x": rect[0], "y": rect[1]},
	}, 1280, 1024); err != nil {
		t.Fatalf("Execute(click select) failed: %v", err)
	}
	activeID, err := chromedp.Run(browserCtx, chromedp.Evaluate[string](`document.activeElement ? document.activeElement.id : ''`))
	if err != nil {
		t.Fatalf("read activeElement failed: %v", err)
	}
	if activeID != "strategy" {
		t.Errorf("activeElement.id after clicking <select> = %q, want \"strategy\" (focus stolen!)", activeID)
	}

	// 2. select_option deterministically picks "Organic (D3-Force)" in 1 turn and fires change.
	res, err := Execute(browserCtx, &genai.FunctionCall{
		Name: "select_option",
		Args: map[string]any{"selector": "Strategy", "option": "Organic (D3-Force)"},
	}, 1280, 1024)
	if err != nil {
		t.Fatalf("Execute(select_option light DOM) failed: %v", err)
	}
	statusText, _ := chromedp.Run(browserCtx, chromedp.Evaluate[string](`document.getElementById('status').innerText`))
	if statusText != "SELECTED:force" {
		t.Errorf("statusText = %q, want SELECTED:force (res=%+v)", statusText, res)
	}

	// 3. select_option pierces open Shadow DOM and fires change.
	if _, err := Execute(browserCtx, &genai.FunctionCall{
		Name: "select_option",
		Args: map[string]any{"selector": "Theme", "option": "Dark Mode"},
	}, 1280, 1024); err != nil {
		t.Fatalf("Execute(select_option shadow DOM) failed: %v", err)
	}
	shadowStatus, _ := chromedp.Run(browserCtx, chromedp.Evaluate[string](`document.getElementById('shadow-host').shadowRoot.getElementById('s-status').textContent`))
	if shadowStatus != "dark" {
		t.Errorf("shadowStatus = %q, want dark", shadowStatus)
	}
}

func TestDragAndDrop_StartEndSchemaAndInterpolatedResize_ChromeIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body style="margin:0;padding:0;">
  <div id="canvas-host"></div>
  <script>
    const host = document.getElementById('canvas-host');
    const sr = host.attachShadow({mode: 'open'});
    sr.innerHTML = '<div id="node" style="position:absolute;left:200px;top:200px;width:160px;height:80px;background:#eef;border:2px solid #2563eb;"><div id="handle" style="position:absolute;right:0;bottom:0;width:16px;height:16px;background:#2563eb;cursor:nwse-resize;"></div></div>';
    const node = sr.getElementById('node');
    const handle = sr.getElementById('handle');
    let dragging = false, sx = 0, sy = 0, sw = 0, sh = 0, moves = 0;
    handle.addEventListener('mousedown', (e) => {
      dragging = true; sx = e.clientX; sy = e.clientY;
      sw = node.offsetWidth; sh = node.offsetHeight;
    });
    window.addEventListener('mousemove', (e) => {
      if (!dragging) return;
      moves++;
      node.style.width = (sw + (e.clientX - sx)) + 'px';
      node.style.height = (sh + (e.clientY - sy)) + 'px';
    });
    window.addEventListener('mouseup', () => { dragging = false; window.__dragMoves = moves; });
  </script>
</body></html>`)
	}))
	defer srv.Close()

	allocOpts := managedChromeExecAllocatorOptions("RiptideDragTest", false)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()

	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	if err := chromedp.Do(browserCtx, chromedp.EmulateViewport(1280, 1024), chromedp.Navigate(srv.URL)); err != nil {
		t.Fatalf("navigate failed: %v", err)
	}

	// Compute normalized coordinates of the Shadow DOM resize handle center, drag +80px right, +60px down.
	coords, err := chromedp.Run(browserCtx, chromedp.Evaluate[[]float64](`(() => {
		const r = document.getElementById('canvas-host').shadowRoot.getElementById('handle').getBoundingClientRect();
		const cx = r.left + r.width / 2;
		const cy = r.top + r.height / 2;
		return [cx / 1280 * 1000, cy / 1024 * 1000, (cx + 80) / 1280 * 1000, (cy + 60) / 1024 * 1000];
	})()`))
	if err != nil || len(coords) != 4 {
		t.Fatalf("measure handle failed: %v", err)
	}

	res, err := Execute(browserCtx, &genai.FunctionCall{
		Name: "drag_and_drop",
		Args: map[string]any{
			"start_x": coords[0],
			"start_y": coords[1],
			"end_x":   coords[2],
			"end_y":   coords[3],
		},
	}, 1280, 1024)
	if err != nil {
		t.Fatalf("Execute(drag_and_drop start_x/end_x) failed: %v (res=%+v)", err, res)
	}

	dims, err := chromedp.Run(browserCtx, chromedp.Evaluate[[]int](`(() => {
		const n = document.getElementById('canvas-host').shadowRoot.getElementById('node');
		return [n.offsetWidth, n.offsetHeight, window.__dragMoves || 0];
	})()`))
	if err != nil || len(dims) != 3 {
		t.Fatalf("read resized dims failed: %v", err)
	}
	if dims[0] < 230 || dims[1] < 130 {
		t.Errorf("resized node dims = %dx%d, want >= 230x130 (from 160x80 + 80x60)", dims[0], dims[1])
	}
	if dims[2] < 4 {
		t.Errorf("drag mousemove count = %d, want >= 4 interpolated steps", dims[2])
	}
	if out, _ := res["output"].(string); !strings.Contains(out, "dragged") {
		t.Errorf("res[output] = %v, want dragged", res["output"])
	}
}
