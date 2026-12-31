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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"google.golang.org/genai"
)

const safetyApprovalTimeout = 5 * time.Minute

// SafetyPrompt describes an active interactive safety confirmation request
// awaiting user approval or denial from the Session Viewer UI.
type SafetyPrompt struct {
	RequestID   string    `json:"request_id"`
	SessionID   string    `json:"session_id"`
	Explanation string    `json:"explanation"`
	CreatedAt   time.Time `json:"created_at"`
}

// CreateSessionRequest is the JSON body for POST /api/v1/sessions.
type CreateSessionRequest struct {
	Prompt                   string `json:"prompt"`
	Model                    string `json:"model,omitempty"`
	MaxTurns                 int    `json:"max_turns,omitempty"`
	Mode                     string `json:"mode,omitempty"`
	UseAXT                   *bool  `json:"use_axt,omitempty"`
	UseWebMCP                *bool  `json:"use_webmcp,omitempty"`
	AllowConsequentialWebMCP bool   `json:"allow_consequential_webmcp,omitempty"`
	MakeGif                  bool   `json:"gif,omitempty"`
	MakeVideo                bool   `json:"video,omitempty"`
	ShowBrowser              bool   `json:"show_browser,omitempty"`
	Width                    int    `json:"width,omitempty"`
	Height                   int    `json:"height,omitempty"`
}

// CreateSessionResponse is the JSON body returned by POST /api/v1/sessions.
type CreateSessionResponse struct {
	SessionID string `json:"session_id"`
	Status    string `json:"status"`
}

// SafetyDecisionRequest is the JSON body for POST /api/v1/sessions/{id}/safety
// and inbound WebSocket {"type":"safety_response",...} frames.
type SafetyDecisionRequest struct {
	Type      string `json:"type,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Approved  bool   `json:"approved"`
}

// RunSessionFunc is the execution hook invoked by the Session Viewer invoker
// (defaults to computer.Run; overridable in unit tests).
type RunSessionFunc func(
	ctx context.Context,
	client *genai.Client,
	sessionsDir, sessionID, prompt string,
	observer computer.Observer,
	safetyHandler computer.SafetyHandler,
	opts computer.RunOptions,
) error

// NewGenAIClientFunc constructs a GenAI client for viewer-launched sessions
// (defaults to genai.NewClient; overridable in unit tests).
type NewGenAIClientFunc func(ctx context.Context, cfg *genai.ClientConfig) (*genai.Client, error)

type managedSession struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}

	mu            sync.Mutex
	active        bool
	pendingSafety *SafetyPrompt
	safetyCh      chan bool
}

type sessionManager struct {
	mu       sync.Mutex
	sessions map[string]*managedSession
}

func newSessionManager() *sessionManager {
	return &sessionManager{
		sessions: make(map[string]*managedSession),
	}
}

func (m *sessionManager) get(sessionID string) *managedSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[sessionID]
}

func (m *sessionManager) register(ms *managedSession) {
	m.mu.Lock()
	m.sessions[ms.id] = ms
	m.mu.Unlock()
}

func (m *sessionManager) isActive(sessionID string) bool {
	ms := m.get(sessionID)
	if ms == nil {
		return false
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return ms.active
}

func (m *sessionManager) pendingSafety(sessionID string) *SafetyPrompt {
	ms := m.get(sessionID)
	if ms == nil {
		return nil
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.pendingSafety == nil {
		return nil
	}
	cp := *ms.pendingSafety
	return &cp
}

func (m *sessionManager) cancelSession(sessionID string) bool {
	ms := m.get(sessionID)
	if ms == nil {
		return false
	}
	ms.mu.Lock()
	active := ms.active
	if ms.pendingSafety != nil && ms.safetyCh != nil {
		select {
		case ms.safetyCh <- false:
		default:
		}
		ms.pendingSafety = nil
		ms.safetyCh = nil
	}
	ms.mu.Unlock()
	if !active {
		return false
	}
	ms.cancel()
	return true
}

func (m *sessionManager) resolveSafety(sessionID, requestID string, approved bool) (*SafetyPrompt, bool) {
	ms := m.get(sessionID)
	if ms == nil {
		return nil, false
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.pendingSafety == nil || ms.safetyCh == nil {
		return nil, false
	}
	if requestID != "" && ms.pendingSafety.RequestID != requestID {
		return nil, false
	}
	resolved := *ms.pendingSafety
	ch := ms.safetyCh
	ms.pendingSafety = nil
	ms.safetyCh = nil
	select {
	case ch <- approved:
	default:
	}
	return &resolved, true
}

// isLocalOrigin returns true when origin is an http/https loopback origin
// (localhost, 127.0.0.1, or [::1]) or explicitly listed in extraAllowed.
func isLocalOrigin(origin string, extraAllowed []string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	for _, allowed := range extraAllowed {
		if strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isAllowedWebSocketOrigin validates the Origin header on WebSocket upgrades.
// Requests without an Origin header (non-browser CLI/tests) are allowed;
// browser requests must originate from loopback or an explicitly configured origin.
func isAllowedWebSocketOrigin(r *http.Request, extraAllowed []string) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	if isLocalOrigin(origin, extraAllowed) {
		return true
	}
	// Also permit exact same-host origin when explicitly bound to a non-loopback host.
	u, err := url.Parse(origin)
	if err == nil && strings.EqualFold(u.Host, r.Host) {
		return true
	}
	return false
}

func (s *Server) ensureManager() *sessionManager {
	s.mgrOnce.Do(func() {
		if s.mgr == nil {
			s.mgr = newSessionManager()
		}
	})
	return s.mgr
}

func (s *Server) createSessionHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req CreateSessionRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON request body: %v", err))
			return
		}
		prompt := strings.TrimSpace(req.Prompt)
		if prompt == "" {
			writeJSONError(w, http.StatusBadRequest, "prompt is required")
			return
		}

		vpW, vpH, err := computer.ResolveViewport(req.Width, req.Height)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		project := strings.TrimSpace(s.googleProject)
		if project == "" {
			project = strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
		}
		if project == "" {
			project = strings.TrimSpace(viper.GetString("google.project"))
		}
		location := strings.TrimSpace(s.googleLocation)
		if location == "" {
			location = strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_LOCATION"))
		}
		if location == "" {
			location = strings.TrimSpace(viper.GetString("google.location"))
		}
		if location == "" {
			location = "global"
		}

		newClientFn := s.newGenAIClient
		if newClientFn == nil {
			if project == "" {
				writeJSONError(w, http.StatusServiceUnavailable, "GOOGLE_CLOUD_PROJECT is not configured; set GOOGLE_CLOUD_PROJECT or run 'riptide config set google.project <id>'")
				return
			}
			newClientFn = genai.NewClient
		}
		runFn := s.runSession
		if runFn == nil {
			runFn = computer.Run
		}

		modelName := strings.TrimSpace(req.Model)
		if modelName == "" {
			modelName = strings.TrimSpace(viper.GetString("model.name"))
		}
		if modelName == "" {
			modelName = computer.DefaultModelName
		}

		maxTurns := req.MaxTurns
		if maxTurns <= 0 {
			maxTurns = viper.GetInt("session.max_turns")
		}
		if maxTurns <= 0 {
			maxTurns = 20
		}

		useAXT := true
		if req.UseAXT != nil {
			useAXT = *req.UseAXT
		}
		useWebMCP := true
		if req.UseWebMCP != nil {
			useWebMCP = *req.UseWebMCP
		}
		mode := strings.TrimSpace(req.Mode)
		if mode == "" {
			mode = "default"
		}

		sessionID := uuid.New().String()
		sessionPath := filepath.Join(sessionsBaseDir, sessionID)
		if err := os.MkdirAll(sessionPath, 0o755); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to create session directory: %v", err))
			return
		}

		logPath := filepath.Join(sessionPath, "session.log")
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to open session log: %v", err))
			return
		}
		_, _ = fmt.Fprintf(logFile, "%s [log] Prompt: %s\n", time.Now().Format("2006/01/02 15:04:05"), prompt)

		runCtx, cancel := context.WithCancel(context.Background())
		client, err := newClientFn(runCtx, &genai.ClientConfig{
			Project:  project,
			Location: location,
			Backend:  genai.BackendVertexAI,
		})
		if err != nil {
			cancel()
			_ = logFile.Close()
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed to initialize GenAI client: %v", err))
			return
		}

		mgr := s.ensureManager()
		ms := &managedSession{
			id:     sessionID,
			cancel: cancel,
			done:   make(chan struct{}),
			active: true,
		}
		mgr.register(ms)

		var logMu sync.Mutex
		writeLogLine := func(ev computer.Event) {
			logMu.Lock()
			defer logMu.Unlock()
			ts := time.Now().Format("2006/01/02 15:04:05")
			_, _ = fmt.Fprintf(logFile, "%s [%s] %s\n", ts, ev.Type, ev.Message)
		}

		observer := func(ev computer.Event) {
			writeLogLine(ev)
			if s.hub != nil {
				if payload, marshalErr := json.Marshal(ev); marshalErr == nil {
					s.hub.Broadcast <- BroadcastMessage{
						SessionID: sessionID,
						Payload:   payload,
					}
				}
			}
		}

		safetyHandler := func(explanation string) bool {
			reqID := uuid.New().String()
			promptObj := &SafetyPrompt{
				RequestID:   reqID,
				SessionID:   sessionID,
				Explanation: explanation,
				CreatedAt:   time.Now().UTC(),
			}
			ch := make(chan bool, 1)

			ms.mu.Lock()
			ms.pendingSafety = promptObj
			ms.safetyCh = ch
			ms.mu.Unlock()

			s.broadcastSafetyEvent("safety_request", promptObj, nil)

			timer := time.NewTimer(safetyApprovalTimeout)
			defer timer.Stop()

			approved := false
			select {
			case approved = <-ch:
			case <-runCtx.Done():
				approved = false
			case <-timer.C:
				approved = false
			}

			ms.mu.Lock()
			if ms.pendingSafety != nil && ms.pendingSafety.RequestID == reqID {
				ms.pendingSafety = nil
				ms.safetyCh = nil
			}
			ms.mu.Unlock()

			s.broadcastSafetyEvent("safety_resolved", promptObj, &approved)
			return approved
		}

		opts := computer.RunOptions{
			MakeGif:                  req.MakeGif,
			MakeVideo:                req.MakeVideo,
			ShowBrowser:              req.ShowBrowser,
			UseAXT:                   useAXT,
			UseWebMCP:                useWebMCP,
			AllowConsequentialWebMCP: req.AllowConsequentialWebMCP,
			MaxTurns:                 maxTurns,
			Mode:                     mode,
			ModelName:                modelName,
			ViewportWidth:            vpW,
			ViewportHeight:           vpH,
		}

		go func() {
			defer func() {
				cancel()
				ms.mu.Lock()
				ms.active = false
				ms.pendingSafety = nil
				ms.safetyCh = nil
				ms.mu.Unlock()
				close(ms.done)
				_ = logFile.Close()
				s.broadcastSessionsList(sessionsBaseDir)
			}()

			runErr := runFn(runCtx, client, sessionsBaseDir, sessionID, prompt, observer, safetyHandler, opts)
			if runErr != nil && !errors.Is(runErr, context.Canceled) {
				observer(computer.Event{
					Type:    computer.EventError,
					Message: fmt.Sprintf("Fatal: %v", runErr),
				})
			} else if errors.Is(runErr, context.Canceled) {
				observer(computer.Event{
					Type:    computer.EventStatus,
					Message: "Session Finished.",
				})
			}
		}()

		s.broadcastSessionsList(sessionsBaseDir)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(CreateSessionResponse{
			SessionID: sessionID,
			Status:    "active",
		})
	}
}

func (s *Server) cancelSessionHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "id")
		if sessionID == "" {
			writeJSONError(w, http.StatusBadRequest, "session id is required")
			return
		}
		if !s.ensureManager().cancelSession(sessionID) {
			writeJSONError(w, http.StatusNotFound, "no active viewer-managed session found for id")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"session_id": sessionID,
			"status":     "canceling",
		})
	}
}

func (s *Server) safetyDecisionHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "id")
		if sessionID == "" {
			writeJSONError(w, http.StatusBadRequest, "session id is required")
			return
		}
		var req SafetyDecisionRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
			return
		}
		resolved, ok := s.ensureManager().resolveSafety(sessionID, req.RequestID, req.Approved)
		if !ok {
			writeJSONError(w, http.StatusNotFound, "no matching pending safety request")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_id": sessionID,
			"request_id": resolved.RequestID,
			"approved":   req.Approved,
		})
	}
}

func (s *Server) broadcastSafetyEvent(frameType string, prompt *SafetyPrompt, approved *bool) {
	if s.hub == nil || prompt == nil {
		return
	}
	frame := map[string]any{
		"type":        frameType,
		"request_id":  prompt.RequestID,
		"session_id":  prompt.SessionID,
		"explanation": prompt.Explanation,
		"created_at":  prompt.CreatedAt,
	}
	if approved != nil {
		frame["approved"] = *approved
	}
	if payload, err := json.Marshal(frame); err == nil {
		s.hub.Broadcast <- BroadcastMessage{
			SessionID: prompt.SessionID,
			Payload:   payload,
		}
	}
}

func (s *Server) broadcastSessionsList(sessionsBaseDir string) {
	if s.hub == nil {
		return
	}
	sessions, err := listSessions(sessionsBaseDir)
	if err != nil {
		return
	}
	frame := map[string]any{
		"type":     "sessions_updated",
		"sessions": sessions,
	}
	if payload, err := json.Marshal(frame); err == nil {
		s.hub.Broadcast <- BroadcastMessage{
			SessionID: sessionsListStreamID,
			Payload:   payload,
		}
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
