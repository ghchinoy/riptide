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

package viewer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorilla/websocket"
)

func setupViewerFixture(t *testing.T) (string, http.Handler) {
	t.Helper()
	dir := t.TempDir()

	// Create minimal frontend/dist fixture.
	assetsDir := filepath.Join(dir, "frontend", "dist", "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", assetsDir, err)
	}
	spaHTML := "<!doctype html><title>Riptide SPA</title><session-viewer-app></session-viewer-app>"
	if err := os.WriteFile(filepath.Join(dir, "frontend", "dist", "index.html"), []byte(spaHTML), 0644); err != nil {
		t.Fatalf("WriteFile(index.html) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "app.js"), []byte("console.log('ok');"), 0644); err != nil {
		t.Fatalf("WriteFile(app.js) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "frontend", "dist", "favicon.svg"), []byte("<svg></svg>"), 0644); err != nil {
		t.Fatalf("WriteFile(favicon.svg) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "frontend", "dist", "favicon.ico"), []byte("fakeico"), 0644); err != nil {
		t.Fatalf("WriteFile(favicon.ico) failed: %v", err)
	}

	// Create a sample session with log and screenshot.
	sessDir := filepath.Join(dir, "sessions", "sess-001", "screenshots")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", sessDir, err)
	}
	sampleLog := strings.Join([]string{
		"2026/12/20 10:00:00 [log] Prompt: Click the button <nil>",
		"2026/12/20 10:00:01 [status] Turn 1/20: Sending request... <nil>",
		"2026/12/20 10:00:02 [thinking] Locating target button <nil>",
		"2026/12/20 10:00:02 [action] Tool Call: click <nil>",
		"2026/12/20 10:00:03 [raw] Model Response {\"ok\":true} <nil>",
		"2026/12/20 10:00:04 [status] Session Finished. <nil>",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "sessions", "sess-001", "session.log"), []byte(sampleLog), 0644); err != nil {
		t.Fatalf("WriteFile(session.log) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "turn_1_post.png"), []byte("fakepng"), 0644); err != nil {
		t.Fatalf("WriteFile(turn_1_post.png) failed: %v", err)
	}

	srv := &Server{hub: NewHub()}
	return dir, srv.routes(dir)
}

func TestViewerRoutes_ListAndGetSession(t *testing.T) {
	_, handler := setupViewerFixture(t)

	// List sessions
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sessions status = %d, want %d", rec.Code, http.StatusOK)
	}
	var sessions []Session
	if err := json.Unmarshal(rec.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("json.Unmarshal(/api/v1/sessions) failed: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("len(GET /api/v1/sessions) = %d, want 1", len(sessions))
	}
	if sessions[0].ID != "sess-001" || sessions[0].Status != "finished" || sessions[0].Prompt != "Click the button" {
		t.Errorf("GET /api/v1/sessions[0] = %+v, want ID=sess-001 Status=finished Prompt=%q", sessions[0], "Click the button")
	}

	// Get session details
	req = httptest.NewRequest(http.MethodGet, "/api/v1/sessions/sess-001", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sessions/sess-001 status = %d, want %d", rec.Code, http.StatusOK)
	}
	var detail struct {
		Session
		Logs []string         `json:"logs"`
		Raw  []map[string]any `json:"raw"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("json.Unmarshal(/api/v1/sessions/sess-001) failed: %v", err)
	}
	if len(detail.Turns) != 1 {
		t.Fatalf("len(GET /api/v1/sessions/sess-001.Turns) = %d, want 1", len(detail.Turns))
	}
	if detail.Turns[0].Action != "click" {
		t.Errorf("GET /api/v1/sessions/sess-001.Turns[0].Action = %q, want %q", detail.Turns[0].Action, "click")
	}
	if len(detail.Raw) != 1 {
		t.Errorf("len(GET /api/v1/sessions/sess-001.Raw) = %d, want 1", len(detail.Raw))
	}
}

func TestViewerRoutes_SPAFallbackAndAssets(t *testing.T) {
	_, handler := setupViewerFixture(t)

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   string
	}{
		{
			name:       "root_serves_spa",
			path:       "/",
			wantStatus: http.StatusOK,
			wantBody:   "<session-viewer-app>",
		},
		{
			name:       "deep_link_session_serves_spa",
			path:       "/sessions/sess-001",
			wantStatus: http.StatusOK,
			wantBody:   "<session-viewer-app>",
		},
		{
			name:       "unknown_ui_route_serves_spa",
			path:       "/settings/profile",
			wantStatus: http.StatusOK,
			wantBody:   "<session-viewer-app>",
		},
		{
			name:       "unknown_api_route_returns_404",
			path:       "/api/v1/does-not-exist",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "missing_session_returns_404",
			path:       "/api/v1/sessions/missing-id",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "static_asset_served",
			path:       "/assets/app.js",
			wantStatus: http.StatusOK,
			wantBody:   "console.log('ok');",
		},
		{
			name:       "favicon_svg_served_directly",
			path:       "/favicon.svg",
			wantStatus: http.StatusOK,
			wantBody:   "<svg></svg>",
		},
		{
			name:       "favicon_ico_served_directly",
			path:       "/favicon.ico",
			wantStatus: http.StatusOK,
			wantBody:   "fakeico",
		},
		{
			name:       "session_screenshot_served",
			path:       "/sessions/sess-001/screenshots/turn_1_post.png",
			wantStatus: http.StatusOK,
			wantBody:   "fakepng",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Errorf("GET %q status = %d, want %d", tc.path, rec.Code, tc.wantStatus)
			}
			if tc.wantBody != "" && !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("GET %q body = %q, want substring %q", tc.path, rec.Body.String(), tc.wantBody)
			}
		})
	}
}

func TestViewerRoutes_EmptySessionsDir(t *testing.T) {
	dir := t.TempDir()
	srv := &Server{hub: NewHub()}
	handler := srv.routes(dir)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sessions (empty dir) status = %d, want %d", rec.Code, http.StatusOK)
	}
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("GET /api/v1/sessions (empty dir) body = %q, want %q", rec.Body.String(), "[]")
	}
}

func TestViewerRoutes_RichTelemetryMultilineAndLargeLogLines(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "sessions", "sess-telemetry")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", sessDir, err)
	}

	// Include a >80KB raw history line to prove the 10 MiB scanner buffer does not truncate.
	hugePadding := strings.Repeat("x", 80*1024)
	richLog := strings.Join([]string{
		`2026/12/20 12:58:46 [log] Prompt: Inspect webmcp-live board <nil>`,
		`2026/12/20 12:58:46 [status] Turn 1/6: Sending request... <nil>`,
		`2026/12/20 12:58:46 [raw] History Request {"pad":"` + hugePadding + `"}`,
		`2026/12/20 12:58:49 [log] Model response received in 2.624s <nil>`,
		`2026/12/20 12:58:49 [raw] Model Response {"modelVersion":"gemini-helium","ok":true}`,
		`2026/12/20 12:58:49 [log] Tokens: prompt=6314 candidates=47 thoughts=60 total=6421 cached=12 <nil>`,
		`2026/12/20 12:58:49 [thinking] [Thinking] **Investigating Board**`,
		``,
		`Second paragraph of thought. <nil>`,
		`2026/12/20 12:58:49 [action] Tool Call: navigate map[url:https://webmcp-live.ghc.wtf/]`,
		`2026/12/20 12:58:50 [action] Tool Call: webmcp_execute_tool map[name:describe_board]`,
		`2026/12/20 12:58:51 [webmcp] Injected WebMCP manifest (17 tool(s), rev=0) map[count:17]`,
		`2026/12/20 12:58:51 [safety] Safety Decision Required clear_board`,
		`2026/12/20 12:58:52 [status] Goal Achieved. <nil>`,
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(sessDir, "session.log"), []byte(richLog), 0644); err != nil {
		t.Fatalf("WriteFile(session.log) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.gif"), []byte("GIF89a"), 0644); err != nil {
		t.Fatalf("WriteFile(session.gif) failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.mp4"), []byte("ftypmp42"), 0644); err != nil {
		t.Fatalf("WriteFile(session.mp4) failed: %v", err)
	}

	srv := &Server{hub: NewHub()}
	handler := srv.routes(dir)

	// Verify list metadata includes model, turn_count, webmcp_count, alert_count.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	listRec := httptest.NewRecorder()
	handler.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sessions status = %d, want %d", listRec.Code, http.StatusOK)
	}
	var listed []Session
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatalf("json.Unmarshal(list) failed: %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("len(listed) = %d, want 1", len(listed))
	}
	if listed[0].Model != "gemini-helium" || listed[0].TurnCount != 1 || listed[0].WebMCPCount != 1 || listed[0].AlertCount != 1 || listed[0].Status != "finished" || !listed[0].HasGIF || !listed[0].HasVideo {
		t.Errorf("listed[0] = %+v, want Model=gemini-helium TurnCount=1 WebMCPCount=1 AlertCount=1 Status=finished HasGIF=true HasVideo=true", listed[0])
	}

	// Verify detail endpoint parses tokens, latency, multi-line thinking, multi-actions, WebMCP & alerts.
	detReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/sess-telemetry", nil)
	detRec := httptest.NewRecorder()
	handler.ServeHTTP(detRec, detReq)
	if detRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/sessions/sess-telemetry status = %d, want %d", detRec.Code, http.StatusOK)
	}
	var detail struct {
		Session
		Logs []string         `json:"logs"`
		Raw  []map[string]any `json:"raw"`
	}
	if err := json.Unmarshal(detRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("json.Unmarshal(detail) failed: %v", err)
	}
	if detail.Model != "gemini-helium" {
		t.Errorf("detail.Model = %q, want %q", detail.Model, "gemini-helium")
	}
	if !detail.HasGIF || detail.GIFPath != "session.gif" || !detail.HasVideo || detail.VideoPath != "session.mp4" {
		t.Errorf("detail media = (HasGIF=%v GIFPath=%q HasVideo=%v VideoPath=%q), want true/session.gif + true/session.mp4",
			detail.HasGIF, detail.GIFPath, detail.HasVideo, detail.VideoPath)
	}
	if detail.Tokens == nil || detail.Tokens.Total != 6421 || detail.Tokens.Thoughts != 60 || detail.Tokens.Cached != 12 {
		t.Errorf("detail.Tokens = %+v, want Total=6421 Thoughts=60 Cached=12", detail.Tokens)
	}
	if detail.TotalModelLatencyMS != 2624 {
		t.Errorf("detail.TotalModelLatencyMS = %d, want 2624", detail.TotalModelLatencyMS)
	}
	if len(detail.Turns) != 1 {
		t.Fatalf("len(detail.Turns) = %d, want 1", len(detail.Turns))
	}
	turn := detail.Turns[0]
	if len(turn.Thinking) != 1 || !strings.Contains(turn.Thinking[0], "Second paragraph of thought.") {
		t.Errorf("turn.Thinking = %#v, want full multi-line thought", turn.Thinking)
	}
	if len(turn.Actions) != 2 {
		t.Errorf("len(turn.Actions) = %d (%v), want 2", len(turn.Actions), turn.Actions)
	}
	if len(turn.WebMCPEvents) != 1 {
		t.Errorf("len(turn.WebMCPEvents) = %d, want 1", len(turn.WebMCPEvents))
	}
	if len(turn.Alerts) != 1 || turn.Alerts[0].Kind != "safety" {
		t.Errorf("turn.Alerts = %+v, want 1 safety alert", turn.Alerts)
	}
}

func TestSessionWatcher_LiveListAndDetailStreams(t *testing.T) {
	dir := t.TempDir()
	sessionsDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", sessionsDir, err)
	}

	hub := NewHub()
	go hub.Run()
	go NewSessionWatcher(sessionsDir, hub, 40*time.Millisecond).Run(t.Context())

	srv := &Server{hub: hub}
	ts := httptest.NewServer(srv.routes(dir))
	defer ts.Close()

	wsBase := "ws" + strings.TrimPrefix(ts.URL, "http")

	// 1. Subscribe to global session list stream.
	listConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/api/v1/sessions/stream", nil)
	if err != nil {
		t.Fatalf("Dial(/api/v1/sessions/stream) failed: %v", err)
	}
	defer func() { _ = listConn.Close() }()

	// Wait briefly for watcher to record empty baseline, then create a new session on disk.
	time.Sleep(100 * time.Millisecond)
	liveDir := filepath.Join(sessionsDir, "sess-live-01")
	if err := os.MkdirAll(filepath.Join(liveDir, "screenshots"), 0755); err != nil {
		t.Fatalf("MkdirAll(liveDir) failed: %v", err)
	}
	initialLog := "2026/12/20 15:00:00 [log] Prompt: Live tail test <nil>\n2026/12/20 15:00:01 [status] Turn 1/5: Sending request... <nil>\n"
	if err := os.WriteFile(filepath.Join(liveDir, "session.log"), []byte(initialLog), 0644); err != nil {
		t.Fatalf("WriteFile(initial session.log) failed: %v", err)
	}

	_ = listConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, listPayload, err := listConn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage(list stream) failed: %v", err)
	}
	var listMsg struct {
		Type     string    `json:"type"`
		Sessions []Session `json:"sessions"`
	}
	if err := json.Unmarshal(listPayload, &listMsg); err != nil {
		t.Fatalf("Unmarshal(listMsg) failed: %v", err)
	}
	if listMsg.Type != "sessions_updated" || len(listMsg.Sessions) != 1 || listMsg.Sessions[0].ID != "sess-live-01" {
		t.Fatalf("listMsg = %+v, want type=sessions_updated with sess-live-01", listMsg)
	}

	// 2. Subscribe to per-session live stream and append a turn + finish marker on disk.
	detConn, _, err := websocket.DefaultDialer.Dial(wsBase+"/api/v1/sessions/sess-live-01/stream", nil)
	if err != nil {
		t.Fatalf("Dial(/api/v1/sessions/sess-live-01/stream) failed: %v", err)
	}
	defer func() { _ = detConn.Close() }()

	time.Sleep(100 * time.Millisecond)
	updatedLog := initialLog +
		"2026/12/20 15:00:02 [thinking] [Thinking] Checking board <nil>\n" +
		"2026/12/20 15:00:02 [action] Tool Call: webmcp_execute_tool map[name:describe_board]\n" +
		"2026/12/20 15:00:03 [status] Goal Achieved. <nil>\n"
	if err := os.WriteFile(filepath.Join(liveDir, "session.log"), []byte(updatedLog), 0644); err != nil {
		t.Fatalf("WriteFile(updated session.log) failed: %v", err)
	}

	_ = detConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, detPayload, err := detConn.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage(detail stream) failed: %v", err)
	}
	var snapMsg struct {
		Type    string                `json:"type"`
		Session SessionDetailResponse `json:"session"`
	}
	if err := json.Unmarshal(detPayload, &snapMsg); err != nil {
		t.Fatalf("Unmarshal(snapMsg) failed: %v", err)
	}
	if snapMsg.Type != "session_snapshot" || snapMsg.Session.Status != "finished" || len(snapMsg.Session.Turns) != 1 {
		t.Fatalf("snapMsg = (type=%q status=%q turns=%d), want (session_snapshot, finished, 1)",
			snapMsg.Type, snapMsg.Session.Status, len(snapMsg.Session.Turns))
	}
}

func TestViewerRoutes_EmbeddedFallbackWithoutDiskDist(t *testing.T) {
	sessionsDir := t.TempDir()
	sessDir := filepath.Join(sessionsDir, "custom-sess")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", sessDir, err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.log"), []byte("2026/12/21 05:00:00 [log] Prompt: Embedded viewer test <nil>\n"), 0644); err != nil {
		t.Fatalf("WriteFile(session.log) failed: %v", err)
	}

	embedded := fstest.MapFS{
		"index.html":     &fstest.MapFile{Data: []byte("<!doctype html><title>Embedded Riptide</title><session-viewer-app></session-viewer-app>")},
		"favicon.svg":    &fstest.MapFile{Data: []byte("<svg id='embedded'></svg>")},
		"assets/app.js":  &fstest.MapFile{Data: []byte("export const embedded = true;")},
	}

	// Point distDir at a non-existent directory to simulate running from /tmp or a Homebrew install.
	missingDist := filepath.Join(t.TempDir(), "does-not-exist")
	srv := &Server{hub: NewHub()}
	handler := srv.routesWithConfig(sessionsDir, missingDist, embedded)

	for _, tc := range []struct {
		path       string
		wantCode   int
		wantSubstr string
	}{
		{"/", http.StatusOK, "Embedded Riptide"},
		{"/sessions/custom-sess", http.StatusOK, "Embedded Riptide"},
		{"/favicon.svg", http.StatusOK, "<svg id='embedded'></svg>"},
		{"/assets/app.js", http.StatusOK, "embedded = true"},
		{"/api/v1/sessions", http.StatusOK, "custom-sess"},
		{"/api/v1/unknown", http.StatusNotFound, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Errorf("GET %s status = %d, want %d (body: %q)", tc.path, rec.Code, tc.wantCode, rec.Body.String())
		}
		if tc.wantSubstr != "" && !strings.Contains(rec.Body.String(), tc.wantSubstr) {
			t.Errorf("GET %s body = %q, want substring %q", tc.path, rec.Body.String(), tc.wantSubstr)
		}
	}
}

func TestViewerRoutes_DiskDistOverridesEmbedded(t *testing.T) {
	diskDist := t.TempDir()
	if err := os.WriteFile(filepath.Join(diskDist, "index.html"), []byte("<!doctype html><title>Disk Dev Override</title>"), 0644); err != nil {
		t.Fatalf("WriteFile(index.html) failed: %v", err)
	}
	embedded := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("<!doctype html><title>Embedded Fallback</title>")},
	}

	srv := &Server{hub: NewHub()}
	handler := srv.routesWithConfig(t.TempDir(), diskDist, embedded)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !strings.Contains(rec.Body.String(), "Disk Dev Override") {
		t.Errorf("GET / body = %q, want Disk Dev Override to take precedence over embedded", rec.Body.String())
	}
}

func TestViewerRoutes_MissingBundleReturns503(t *testing.T) {
	srv := &Server{hub: NewHub()}
	handler := srv.routesWithConfig(t.TempDir(), filepath.Join(t.TempDir(), "missing"), nil)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET / without bundle status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if !strings.Contains(rec.Body.String(), "make frontend-build") {
		t.Errorf("GET / 503 body = %q, want build hint", rec.Body.String())
	}

	// API must still serve cleanly even without a frontend bundle.
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	apiRec := httptest.NewRecorder()
	handler.ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusOK {
		t.Errorf("GET /api/v1/sessions without bundle status = %d, want %d", apiRec.Code, http.StatusOK)
	}
}
