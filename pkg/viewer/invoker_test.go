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
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/gorilla/websocket"
	"google.golang.org/genai"
)

func TestSecurityHardening_DefaultLoopbackAndOriginRestriction(t *testing.T) {
	if defaultServer.port != "127.0.0.1:8083" {
		t.Errorf("defaultServer.port = %q, want 127.0.0.1:8083", defaultServer.port)
	}

	dir := t.TempDir()
	hub := NewHub()
	go hub.Run()
	srv := &Server{hub: hub}
	ts := httptest.NewServer(srv.routesWithConfig(dir, "", nil))
	defer ts.Close()

	// 1. CORS allows loopback origins (e.g., local Vite dev server).
	req, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/v1/sessions", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("CORS preflight localhost failed: %v", err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Errorf("localhost Access-Control-Allow-Origin = %q, want http://localhost:5173", got)
	}

	// 2. CORS denies untrusted cross-site origins.
	evilReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/v1/sessions", nil)
	evilReq.Header.Set("Origin", "https://evil.example.com")
	evilReq.Header.Set("Access-Control-Request-Method", "POST")
	evilResp, err := http.DefaultClient.Do(evilReq)
	if err != nil {
		t.Fatalf("CORS preflight evil failed: %v", err)
	}
	_ = evilResp.Body.Close()
	if got := evilResp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("untrusted origin got Access-Control-Allow-Origin = %q, want empty", got)
	}

	// 3. WebSocket CheckOrigin rejects untrusted origins.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/sessions/stream"
	badHeaders := http.Header{"Origin": []string{"https://evil.example.com"}}
	if conn, wsResp, err := websocket.DefaultDialer.Dial(wsURL, badHeaders); err == nil {
		_ = conn.Close()
		t.Fatalf("expected WebSocket dial from evil origin to fail, succeeded")
	} else if wsResp != nil && wsResp.StatusCode != http.StatusForbidden {
		t.Errorf("WebSocket rejected status = %d, want %d", wsResp.StatusCode, http.StatusForbidden)
	}

	// 4. WebSocket CheckOrigin permits loopback origin.
	okHeaders := http.Header{"Origin": []string{"http://127.0.0.1:8083"}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, okHeaders)
	if err != nil {
		t.Fatalf("expected WebSocket dial from loopback origin to succeed: %v", err)
	}
	_ = conn.Close()
}

func TestInvoker_CreateSafetyApprovalAndCancel(t *testing.T) {
	dir := t.TempDir()
	hub := NewHub()
	go hub.Run()

	safetyDecisionCh := make(chan bool, 1)
	startedCh := make(chan struct{}, 1)
	finishedCh := make(chan struct{}, 1)

	srv := &Server{
		hub:            hub,
		googleProject:  "test-project",
		googleLocation: "global",
		newGenAIClient: func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
			return nil, nil
		},
		runSession: func(ctx context.Context, _ *genai.Client, _ string, _ string, _ string, obs computer.Observer, safety computer.SafetyHandler, opts computer.RunOptions) error {
			startedCh <- struct{}{}
			obs(computer.Event{Type: computer.EventStatus, Message: "Turn 1/5: Sending request..."})
			approved := safety("Confirm destructive WebMCP tool clear_board")
			safetyDecisionCh <- approved
			obs(computer.Event{Type: computer.EventStatus, Message: "Goal Achieved."})
			obs(computer.Event{Type: computer.EventStatus, Message: "Session Finished."})
			close(finishedCh)
			return nil
		},
	}

	ts := httptest.NewServer(srv.routesWithConfig(dir, "", nil))
	defer ts.Close()

	// 1. Empty prompt returns 400.
	badResp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json", strings.NewReader(`{"prompt":"   "}`))
	if err != nil {
		t.Fatalf("POST empty prompt: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty prompt status = %d, want 400", badResp.StatusCode)
	}

	// 2. Valid POST /api/v1/sessions launches session and returns 201.
	body, _ := json.Marshal(CreateSessionRequest{
		Prompt:   "Clear the board after confirmation",
		Model:    "gemini-helium",
		MaxTurns: 5,
	})
	resp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/v1/sessions: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/sessions status = %d, want 201", resp.StatusCode)
	}
	var created CreateSessionResponse
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.SessionID == "" || created.Status != "active" {
		t.Fatalf("unexpected create response: %+v", created)
	}

	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session to start")
	}

	// Wait briefly for pending_safety to be registered.
	deadline := time.Now().Add(3 * time.Second)
	var detail SessionDetailResponse
	for time.Now().Before(deadline) {
		getResp, err := http.Get(ts.URL + "/api/v1/sessions/" + created.SessionID)
		if err == nil {
			_ = json.NewDecoder(getResp.Body).Decode(&detail)
			_ = getResp.Body.Close()
			if detail.PendingSafety != nil {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if detail.PendingSafety == nil || !detail.Managed {
		t.Fatalf("expected managed=true and non-nil pending_safety, got managed=%v pending=%+v", detail.Managed, detail.PendingSafety)
	}

	// 3. Connect WebSocket to session stream, verify pending safety_request is replayed,
	//    and approve via WebSocket safety_response.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/sessions/" + created.SessionID + "/stream"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial session stream: %v", err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, rawMsg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read replayed safety_request: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(rawMsg, &frame); err != nil {
		t.Fatalf("unmarshal WS frame: %v", err)
	}
	if frame["type"] != "safety_request" || frame["request_id"] != detail.PendingSafety.RequestID {
		t.Fatalf("unexpected replayed WS frame: %+v", frame)
	}

	reply, _ := json.Marshal(SafetyDecisionRequest{
		Type:      "safety_response",
		RequestID: detail.PendingSafety.RequestID,
		Approved:  true,
	})
	if err := conn.WriteMessage(websocket.TextMessage, reply); err != nil {
		t.Fatalf("write safety_response: %v", err)
	}

	select {
	case approved := <-safetyDecisionCh:
		if !approved {
			t.Errorf("expected safety decision=true, got false")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for safety decision delivery")
	}

	select {
	case <-finishedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session completion")
	}
}

func TestInvoker_CancelSession(t *testing.T) {
	dir := t.TempDir()
	hub := NewHub()
	go hub.Run()

	canceledCh := make(chan struct{}, 1)
	srv := &Server{
		hub:           hub,
		googleProject: "test-project",
		newGenAIClient: func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
			return nil, nil
		},
		runSession: func(ctx context.Context, _ *genai.Client, _ string, _ string, _ string, _ computer.Observer, _ computer.SafetyHandler, _ computer.RunOptions) error {
			<-ctx.Done()
			canceledCh <- struct{}{}
			return ctx.Err()
		},
	}

	ts := httptest.NewServer(srv.routesWithConfig(dir, "", nil))
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/v1/sessions", "application/json", strings.NewReader(`{"prompt":"Long running task"}`))
	if err != nil {
		t.Fatalf("POST /api/v1/sessions: %v", err)
	}
	var created CreateSessionResponse
	_ = json.NewDecoder(resp.Body).Decode(&created)
	_ = resp.Body.Close()

	cancelResp, err := http.Post(ts.URL+"/api/v1/sessions/"+created.SessionID+"/cancel", "application/json", nil)
	if err != nil {
		t.Fatalf("POST cancel: %v", err)
	}
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel status = %d, want 200", cancelResp.StatusCode)
	}

	select {
	case <-canceledCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session context cancellation")
	}
}
