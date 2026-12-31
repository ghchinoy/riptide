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
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

func TestResolveViewport(t *testing.T) {
	tests := []struct {
		name      string
		inW, inH  int
		wantW     int
		wantH     int
		wantError bool
	}{
		{"defaults when zero", 0, 0, DefaultViewportWidth, DefaultViewportHeight, false},
		{"custom 1440x900", 1440, 900, 1440, 900, false},
		{"override width only", 1920, 0, 1920, DefaultViewportHeight, false},
		{"override height only", 0, 800, DefaultViewportWidth, 800, false},
		{"min bounds ok", MinViewportDim, MinViewportDim, MinViewportDim, MinViewportDim, false},
		{"max bounds ok", MaxViewportDim, MaxViewportDim, MaxViewportDim, MaxViewportDim, false},
		{"too narrow", 200, 800, 0, 0, true},
		{"too short", 1280, 100, 0, 0, true},
		{"negative width", -10, 800, 0, 0, true},
		{"too wide", 9000, 1080, 0, 0, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, h, err := ResolveViewport(tc.inW, tc.inH)
			if tc.wantError {
				if err == nil {
					t.Fatalf("ResolveViewport(%d, %d) = (%d, %d, nil), want error", tc.inW, tc.inH, w, h)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveViewport(%d, %d) unexpected error: %v", tc.inW, tc.inH, err)
			}
			if w != tc.wantW || h != tc.wantH {
				t.Errorf("ResolveViewport(%d, %d) = (%d, %d), want (%d, %d)", tc.inW, tc.inH, w, h, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestCustomViewport_ChromedpCoordinateDenormalization(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome custom viewport test in -short mode")
	}

	const customW, customH = 900, 700
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<!doctype html><html><body style="margin:0;padding:0">
<button id="target" style="position:absolute;left:400px;top:300px;width:100px;height:100px"
  onclick="this.dataset.clicked='yes'">Target</button>
</body></html>`)
	}))
	defer srv.Close()

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(),
		managedChromeExecAllocatorOptionsWithViewport("RiptideViewportTest", false, customW, customH)...)
	defer allocCancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	ctx, timeoutCancel := context.WithTimeout(ctx, 20*time.Second)
	defer timeoutCancel()

	if err := chromedp.Do(ctx,
		chromedp.EmulateViewport(customW, customH),
		chromedp.Navigate(srv.URL),
		chromedp.WaitReady(chromedp.CSS("#target")),
	); err != nil {
		t.Fatalf("setup custom viewport page: %v", err)
	}

	dims, err := chromedp.Run(ctx, chromedp.Evaluate[[]int](`[window.innerWidth, window.innerHeight]`))
	if err != nil {
		t.Fatalf("evaluate viewport dims: %v", err)
	}
	if len(dims) != 2 || dims[0] != customW || dims[1] != customH {
		t.Fatalf("viewport dims = %v, want [%d %d]", dims, customW, customH)
	}

	// Button center is (450, 350) in 900x700 => normalized (500, 500).
	_, err = Execute(ctx, &genai.FunctionCall{
		Name: "click",
		Args: map[string]any{"x": 500.0, "y": 500.0},
	}, customW, customH)
	if err != nil {
		t.Fatalf("Execute(click) failed: %v", err)
	}

	clicked, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.getElementById('target').dataset.clicked || ''`))
	if err != nil {
		t.Fatalf("evaluate clicked: %v", err)
	}
	if clicked != "yes" {
		t.Errorf("button dataset.clicked = %q, want \"yes\" (coordinate denormalization for %dx%d failed)", clicked, customW, customH)
	}
}
