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
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

func TestScreencastRecorder_MissingOutputPath(t *testing.T) {
	rec := NewScreencastRecorder("", ScreencastOptions{})
	if err := rec.Start(context.Background()); err == nil {
		t.Fatal("Start() with empty outputPath = nil, want error")
	}
}

func TestScreencastRecorder_MissingFFmpeg(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	rec := NewScreencastRecorder(filepath.Join(t.TempDir(), "session.mp4"), ScreencastOptions{})
	err := rec.Start(context.Background())
	if err == nil {
		t.Fatal("Start() without ffmpeg on PATH = nil, want error")
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("Start() error = %q, want mention of ffmpeg", err.Error())
	}
}

func TestScreencastRecorder_StopBeforeStartIsNoOp(t *testing.T) {
	rec := NewScreencastRecorder(filepath.Join(t.TempDir(), "session.mp4"), ScreencastOptions{})
	stats, err := rec.Stop()
	if err != nil {
		t.Fatalf("Stop() before Start() returned error: %v", err)
	}
	if stats.Frames != 0 || stats.Dropped != 0 {
		t.Errorf("Stop() stats = %+v, want zero stats", stats)
	}
}

func TestScreencastRecorder_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome screencast integration test in -short mode")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skipf("skipping screencast integration test: ffmpeg not found on PATH: %v", err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><style>
  body { margin: 0; font-family: sans-serif; transition: background 120ms linear; }
  #box { width: 140px; height: 140px; background: #0f766e; color: #fff; display: flex; align-items: center; justify-content: center; font-size: 28px; }
</style></head>
<body>
  <div id="box">0</div>
  <script>
    let n = 0;
    const colors = ['#0f766e', '#0369a1', '#b45309', '#be123c'];
    setInterval(() => {
      n++;
      const box = document.getElementById('box');
      box.textContent = String(n);
      box.style.transform = 'translateX(' + (n * 18) + 'px)';
      box.style.background = colors[n % colors.length];
      document.body.style.background = (n % 2 === 0) ? '#f8fafc' : '#e2e8f0';
    }, 80);
  </script>
</body>
</html>`))
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.NoSandbox,
		chromedp.DisableGPU,
		chromedp.Headless,
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, allocOpts...)
	defer allocCancel()

	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	if err := chromedp.Do(browserCtx, chromedp.EmulateViewport(640, 480)); err != nil {
		t.Fatalf("EmulateViewport failed: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "session.mp4")
	rec := NewScreencastRecorder(outPath, ScreencastOptions{
		MaxWidth:  640,
		MaxHeight: 480,
		Quality:   75,
	})
	if err := rec.Start(browserCtx); err != nil {
		t.Fatalf("ScreencastRecorder.Start failed: %v", err)
	}

	if err := chromedp.Do(browserCtx,
		chromedp.Navigate(ts.URL),
		chromedp.WaitVisible(chromedp.CSS("#box")),
		chromedp.Sleep(700*time.Millisecond),
	); err != nil {
		_, _ = rec.Stop()
		t.Fatalf("browser interaction failed: %v", err)
	}

	stats, err := rec.Stop()
	if err != nil {
		t.Fatalf("ScreencastRecorder.Stop failed: %v", err)
	}
	if stats.Frames == 0 {
		t.Fatalf("ScreencastRecorder captured 0 frames, want >= 1")
	}

	// Second Stop() must be idempotent.
	stats2, err := rec.Stop()
	if err != nil {
		t.Fatalf("second Stop() returned error: %v", err)
	}
	if stats2.Frames != stats.Frames {
		t.Errorf("second Stop() frames = %d, want %d", stats2.Frames, stats.Frames)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile(%q) failed: %v", outPath, err)
	}
	if len(data) < 64 {
		t.Fatalf("session.mp4 size = %d bytes, want >= 64", len(data))
	}
	// ISO Base Media / MP4 container starts with an 'ftyp' box at bytes 4..7.
	if !bytes.Contains(data[:32], []byte("ftyp")) {
		t.Errorf("session.mp4 header %x does not contain MP4 'ftyp' signature", data[:32])
	}
}
