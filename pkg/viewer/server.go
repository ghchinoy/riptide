package viewer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/riptide/frontend"
	"github.com/ghchinoy/riptide/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/gorilla/websocket"
)

const maxLogLineBytes = 10 * 1024 * 1024 // 10 MiB to handle multi-turn raw history lines.

var (
	logTimestampPrefixRe = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)
	turnRe               = regexp.MustCompile(`\[status\] Turn (\d+)/`)
	promptRe             = regexp.MustCompile(`\[log\] Prompt: (.+)`)
	thinkingRe           = regexp.MustCompile(`\[thinking\] (.+)`)
	actionRe             = regexp.MustCompile(`\[action\] Tool Call: (.+)`)
	logRe                = regexp.MustCompile(`\[log\] (.+)`)
	rawRe                = regexp.MustCompile(`\[raw\] (.*?)\s*(\{.*\}|\[.*\]|&?\{.*)`)
	rawFallbackRe        = regexp.MustCompile(`\[raw\] (.+)`)
	tokensRe             = regexp.MustCompile(`Tokens:\s+prompt=(\d+)\s+candidates=(\d+)\s+thoughts=(\d+)\s+total=(\d+)(?:\s+cached=(\d+))?`)
	latencyRe            = regexp.MustCompile(`Model response received in ([0-9.]+(?:ns|us|µs|ms|s|m|h)+)`)
	modelVersionRe       = regexp.MustCompile(`"modelVersion"\s*:\s*"([^"]+)"`)
	webmcpRe             = regexp.MustCompile(`\[webmcp\] (.+)`)
	safetyRe             = regexp.MustCompile(`\[safety\] (.+)`)
	promptInjectionRe    = regexp.MustCompile(`\[prompt_injection\] (.+)`)
	loopRe               = regexp.MustCompile(`\[loop\] (.+)`)
	hallucinationRe      = regexp.MustCompile(`\[hallucination\] (.+)`)
	errorEventRe         = regexp.MustCompile(`\[error\] (.+)`)
)

// TokenUsage captures per-turn or aggregated session token counts.
type TokenUsage struct {
	Prompt     int `json:"prompt"`
	Candidates int `json:"candidates"`
	Thoughts   int `json:"thoughts"`
	Cached     int `json:"cached"`
	Total      int `json:"total"`
}

func (u *TokenUsage) add(other TokenUsage) {
	u.Prompt += other.Prompt
	u.Candidates += other.Candidates
	u.Thoughts += other.Thoughts
	u.Cached += other.Cached
	u.Total += other.Total
}

// SessionAlert records a safety, prompt-injection, loop, hallucination, or error event.
type SessionAlert struct {
	Turn    int    `json:"turn,omitempty"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// WebMCPLogEvent records a WebMCP manifest or execution event from the session log.
type WebMCPLogEvent struct {
	Turn    int    `json:"turn,omitempty"`
	Message string `json:"message"`
}

// Session represents a recorded or live Riptide session.
type Session struct {
	ID                  string           `json:"id"`
	Timestamp           time.Time        `json:"timestamp"`
	Prompt              string           `json:"prompt"`
	LogPath             string           `json:"log_path"`
	Status              string           `json:"status"` // "active" or "finished"
	Model               string           `json:"model,omitempty"`
	TurnCount           int              `json:"turn_count,omitempty"`
	Tokens              *TokenUsage      `json:"tokens,omitempty"`
	TotalModelLatencyMS int64            `json:"total_model_latency_ms,omitempty"`
	WebMCPCount         int              `json:"webmcp_count,omitempty"`
	AlertCount          int              `json:"alert_count,omitempty"`
	HasGIF              bool             `json:"has_gif,omitempty"`
	GIFPath             string           `json:"gif_path,omitempty"`
	HasVideo            bool             `json:"has_video,omitempty"`
	VideoPath           string           `json:"video_path,omitempty"`
	WebMCPEvents        []WebMCPLogEvent `json:"webmcp_events,omitempty"`
	Alerts              []SessionAlert   `json:"alerts,omitempty"`
	Turns               []Turn           `json:"turns,omitempty"`
}

// Turn represents a single model-action turn within a session.
type Turn struct {
	Index          int            `json:"index"`
	Thinking       []string       `json:"thinking"`
	Action         string         `json:"action"`
	Actions        []string       `json:"actions,omitempty"`
	Screenshot     string         `json:"screenshot"`
	FullPage       string         `json:"full_page"`
	ModelLatencyMS int64          `json:"model_latency_ms,omitempty"`
	Tokens         *TokenUsage    `json:"tokens,omitempty"`
	WebMCPEvents   []string       `json:"webmcp_events,omitempty"`
	Alerts         []SessionAlert `json:"alerts,omitempty"`
}

// SessionDetailResponse is the JSON payload returned by GET /api/v1/sessions/{id}
// and streamed by SessionWatcher in session_snapshot frames.
type SessionDetailResponse struct {
	Session
	Logs          []string         `json:"logs"`
	Raw           []map[string]any `json:"raw"`
	Managed       bool             `json:"managed,omitempty"`
	PendingSafety *SafetyPrompt    `json:"pending_safety,omitempty"`
}

// Config controls the Session Viewer HTTP server.
type Config struct {
	Addr           string   // Listen address (e.g. "127.0.0.1:8083"). Defaults to "127.0.0.1:8083".
	SessionsDir    string   // Directory containing session subdirectories. Defaults to "<cwd>/sessions".
	DistDir        string   // Optional on-disk frontend/dist override for local dev. Defaults to "<cwd>/frontend/dist".
	EmbeddedFS     fs.FS    // Optional embedded frontend/dist FS override (defaults to frontend.DistFS()).
	AllowedOrigins []string // Optional extra CORS/WebSocket origins beyond loopback (localhost/127.0.0.1/[::1]).
	GoogleProject  string   // Optional GCP project override for POST /api/v1/sessions.
	GoogleLocation string   // Optional GCP location override for POST /api/v1/sessions (default "global").
}

// Server represents the viewer HTTP server.
type Server struct {
	port           string
	sessionsDir    string
	distDir        string
	embeddedFS     fs.FS
	allowedOrigins []string
	googleProject  string
	googleLocation string
	hub            *Hub

	mgrOnce        sync.Once
	mgr            *sessionManager
	runSession     RunSessionFunc
	newGenAIClient NewGenAIClientFunc
}

// Global server instance
var defaultServer *Server

func init() {
	defaultServer = &Server{
		port: "127.0.0.1:8083",
		hub:  NewHub(),
	}
	go defaultServer.hub.Run()
}

// Start initializes and runs the session viewer web server on the given address.
func Start(port string) error {
	return StartWithConfig(Config{Addr: port})
}

// StartWithConfig initializes and runs the session viewer web server using cfg.
func StartWithConfig(cfg Config) error {
	if cfg.Addr != "" {
		defaultServer.port = cfg.Addr
	}
	defaultServer.sessionsDir = cfg.SessionsDir
	defaultServer.distDir = cfg.DistDir
	defaultServer.embeddedFS = cfg.EmbeddedFS
	defaultServer.allowedOrigins = cfg.AllowedOrigins
	defaultServer.googleProject = cfg.GoogleProject
	defaultServer.googleLocation = cfg.GoogleLocation
	return defaultServer.Start()
}

// BroadcastEvent allows an external process (like the agent loop) to send an event to all connected UI clients.
func BroadcastEvent(sessionID string, payload []byte) {
	if defaultServer != nil && defaultServer.hub != nil {
		defaultServer.hub.Broadcast <- BroadcastMessage{
			SessionID: sessionID,
			Payload:   payload,
		}
	}
}

// Start initializes and runs the session viewer web server.
func (s *Server) Start() error {
	utils.LoadConfig()
	workDir, _ := os.Getwd()

	sessionsBaseDir := s.sessionsDir
	if sessionsBaseDir == "" {
		sessionsBaseDir = filepath.Join(workDir, "sessions")
	}
	distDir := s.distDir
	if distDir == "" {
		distDir = filepath.Join(workDir, "frontend", "dist")
	}
	embeddedFS := s.embeddedFS
	if embeddedFS == nil {
		if emb, ok := frontend.DistFS(); ok {
			embeddedFS = emb
		}
	}

	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()
	go NewSessionWatcher(sessionsBaseDir, s.hub, defaultWatchInterval).Run(watchCtx)

	r := s.routesWithConfig(sessionsBaseDir, distDir, embeddedFS)

	fmt.Printf("Session Viewer backend listening on %s\n", s.port)
	return http.ListenAndServe(s.port, r)
}

// routes constructs the chi HTTP router rooted at workDir (expecting
// sessions/ and frontend/dist/ beneath workDir, with embedded fallback).
func (s *Server) routes(workDir string) http.Handler {
	var embeddedFS fs.FS
	if emb, ok := frontend.DistFS(); ok {
		embeddedFS = emb
	}
	return s.routesWithConfig(
		filepath.Join(workDir, "sessions"),
		filepath.Join(workDir, "frontend", "dist"),
		embeddedFS,
	)
}

// resolveUIFS selects the active UI filesystem:
//  1. On-disk distDir when index.html exists (enables instant Vite dev rebuilds).
//  2. Embedded fs.FS when index.html is compiled into the binary.
//  3. nil if neither bundle is available.
func resolveUIFS(distDir string, embeddedFS fs.FS) fs.FS {
	if distDir != "" {
		if info, err := os.Stat(filepath.Join(distDir, "index.html")); err == nil && !info.IsDir() {
			return os.DirFS(distDir)
		}
	}
	if embeddedFS != nil {
		if info, err := fs.Stat(embeddedFS, "index.html"); err == nil && !info.IsDir() {
			return embeddedFS
		}
	}
	return nil
}

func (s *Server) routesWithConfig(sessionsBaseDir, distDir string, embeddedFS fs.FS) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowOriginFunc: func(_ *http.Request, origin string) bool {
			return isLocalOrigin(origin, s.allowedOrigins)
		},
		AllowedMethods: []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Content-Type"},
	}))

	uiFS := resolveUIFS(distDir, embeddedFS)

	// Helper to serve the SPA index from disk override or embedded bundle.
	serveSPA := func(w http.ResponseWriter, r *http.Request) {
		if uiFS == nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Riptide Session Viewer</title></head><body><h1>Session Viewer frontend bundle not found</h1><p>Build the web UI with <code>make frontend-build</code> (or <code>cd frontend &amp;&amp; npm ci &amp;&amp; npm run build</code>) before compiling or running from source.</p></body></html>`))
			return
		}
		data, err := fs.ReadFile(uiFS, "index.html")
		if err != nil {
			http.Error(w, "Session Viewer index.html unreadable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(data)
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/sessions", listSessionsHandler(sessionsBaseDir))
		r.Post("/sessions", s.createSessionHandler(sessionsBaseDir))
		r.Get("/sessions/stream", s.serveListWs) // Global session-list live stream
		r.Get("/sessions/{id}", s.getSessionWithStateHandler(sessionsBaseDir))
		r.Post("/sessions/{id}/cancel", s.cancelSessionHandler())
		r.Post("/sessions/{id}/safety", s.safetyDecisionHandler())
		r.Get("/sessions/{id}/stream", s.serveWs) // Per-session live stream

		// Serve sessions content (logs, screenshots) under API.
		r.Handle("/sessions/*", http.StripPrefix("/api/v1/sessions/", http.FileServer(http.Dir(sessionsBaseDir))))
	})

	// Serve sessions at root too for direct asset access if needed by frontend.
	r.Get("/sessions/*", func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.RouteContext(r.Context())
		pathPrefix := strings.TrimSuffix(rctx.RoutePattern(), "/*")

		// Check if file exists and is not a dir.
		relPath := filepath.Clean("/" + chi.URLParam(r, "*"))
		file := filepath.Join(sessionsBaseDir, relPath)
		if info, err := os.Stat(file); err == nil && !info.IsDir() {
			fileServer := http.StripPrefix(pathPrefix, http.FileServer(http.Dir(sessionsBaseDir)))
			fileServer.ServeHTTP(w, r)
			return
		}

		// If it's a directory (like a trailing slash URL) or doesn't exist, serve the SPA.
		serveSPA(w, r)
	})

	// Serve compiled JS/CSS assets from disk override or embedded bundle.
	if uiFS != nil {
		r.Handle("/assets/*", http.FileServer(http.FS(uiFS)))
	} else {
		r.Handle("/assets/*", http.NotFoundHandler())
	}

	// Serve root static files (such as /favicon.svg and /favicon.ico) from
	// disk override or embedded bundle before falling back to SPA routing.
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api") {
			http.NotFound(w, r)
			return
		}
		if uiFS != nil {
			cleanRel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
			if cleanRel != "" && cleanRel != "index.html" {
				if info, err := fs.Stat(uiFS, cleanRel); err == nil && !info.IsDir() {
					http.ServeFileFS(w, r, uiFS, cleanRel)
					return
				}
			}
		}
		serveSPA(w, r)
	})

	return r
}

func newLogScanner(f *os.File) *bufio.Scanner {
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLogLineBytes)
	return scanner
}

func cleanLogField(s string) string {
	return strings.TrimSpace(strings.TrimSuffix(s, " <nil>"))
}

// ListSessions returns all recorded sessions under sessionsBaseDir sorted newest-first.
func ListSessions(sessionsBaseDir string) ([]Session, error) {
	return listSessions(sessionsBaseDir)
}

func listSessions(sessionsBaseDir string) ([]Session, error) {
	entries, err := os.ReadDir(sessionsBaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Session{}, nil
		}
		return nil, err
	}

	sessions := make([]Session, 0)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		id := entry.Name()
		logPath := filepath.Join(sessionsBaseDir, id, "session.log")
		if _, err := os.Stat(logPath); os.IsNotExist(err) {
			continue
		}

		info, _ := entry.Info()
		meta := peekMetadata(logPath)
		gifPath, videoPath := detectSessionMedia(filepath.Join(sessionsBaseDir, id))

		sessions = append(sessions, Session{
			ID:          id,
			Timestamp:   info.ModTime(),
			Prompt:      meta.prompt,
			LogPath:     "session.log",
			Status:      meta.status,
			Model:       meta.model,
			TurnCount:   meta.turnCount,
			WebMCPCount: meta.webmcpCount,
			AlertCount:  meta.alertCount,
			HasGIF:      gifPath != "",
			GIFPath:     gifPath,
			HasVideo:    videoPath != "",
			VideoPath:   videoPath,
		})
	}
	// Sort by newest first.
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].Timestamp.After(sessions[j].Timestamp)
	})
	return sessions, nil
}

func listSessionsHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessions, err := listSessions(sessionsBaseDir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sessions)
	}
}

var (
	errInvalidSessionID = errors.New("invalid session ID")
	errSessionNotFound  = errors.New("session not found")
)

func getSessionHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		resp, err := parseSessionDetail(sessionsBaseDir, id)
		if err != nil {
			switch {
			case errors.Is(err, errInvalidSessionID):
				http.Error(w, "Invalid session ID", http.StatusBadRequest)
			case errors.Is(err, errSessionNotFound):
				http.Error(w, "Session not found", http.StatusNotFound)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// GetSessionDetail parses and returns the full telemetry, turns, and logs for
// a recorded session ID under sessionsBaseDir.
func GetSessionDetail(sessionsBaseDir, id string) (*SessionDetailResponse, error) {
	return parseSessionDetail(sessionsBaseDir, id)
}

func parseSessionDetail(sessionsBaseDir, id string) (*SessionDetailResponse, error) {
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return nil, errInvalidSessionID
	}
	logPath := filepath.Join(sessionsBaseDir, id, "session.log")

	info, err := os.Stat(logPath)
	if os.IsNotExist(err) {
		return nil, errSessionNotFound
	}
	if err != nil {
		return nil, err
	}

	gifPath, videoPath := detectSessionMedia(filepath.Join(sessionsBaseDir, id))
	session := Session{
		ID:        id,
		Timestamp: info.ModTime(),
		LogPath:   "session.log",
		Status:    "active",
		HasGIF:    gifPath != "",
		GIFPath:   gifPath,
		HasVideo:  videoPath != "",
		VideoPath: videoPath,
	}

	file, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

		var turns []Turn
		var currentTurn *Turn
		var sessionLogs []string
		var sessionRaw []map[string]any
		var totalTokens TokenUsage
		var hasTokens bool
		inThinking := false

		recordAlert := func(kind, msg string) {
			turnIdx := 0
			if currentTurn != nil {
				turnIdx = currentTurn.Index
			}
			alert := SessionAlert{Turn: turnIdx, Kind: kind, Message: cleanLogField(msg)}
			session.Alerts = append(session.Alerts, alert)
			if currentTurn != nil {
				currentTurn.Alerts = append(currentTurn.Alerts, alert)
			}
		}

		scanner := newLogScanner(file)
		for scanner.Scan() {
			line := scanner.Text()

			// Multi-line continuation of a [thinking] block (no leading timestamp).
			if !logTimestampPrefixRe.MatchString(line) {
				if inThinking && currentTurn != nil && len(currentTurn.Thinking) > 0 {
					cont := strings.TrimSuffix(line, " <nil>")
					idx := len(currentTurn.Thinking) - 1
					if cont != "" || strings.TrimSpace(currentTurn.Thinking[idx]) != "" {
						currentTurn.Thinking[idx] = strings.TrimRight(currentTurn.Thinking[idx]+"\n"+cont, " \t")
					}
					if strings.HasSuffix(line, " <nil>") {
						inThinking = false
					}
				}
				continue
			}
			inThinking = false

			if isTerminalLogLine(line) {
				session.Status = "finished"
			}

			if m := promptRe.FindStringSubmatch(line); len(m) > 1 {
				session.Prompt = cleanLogField(m[1])
			}

			if m := logRe.FindStringSubmatch(line); len(m) > 1 {
				msg := cleanLogField(m[1])
				if !strings.HasPrefix(msg, "Prompt:") {
					sessionLogs = append(sessionLogs, msg)
				}
				if tm := tokensRe.FindStringSubmatch(msg); len(tm) >= 5 {
					usage := parseTokenMatch(tm)
					totalTokens.add(usage)
					hasTokens = true
					if currentTurn != nil {
						if currentTurn.Tokens == nil {
							copyUsage := usage
							currentTurn.Tokens = &copyUsage
						} else {
							currentTurn.Tokens.add(usage)
						}
					}
				}
				if lm := latencyRe.FindStringSubmatch(msg); len(lm) > 1 {
					if d, parseErr := time.ParseDuration(lm[1]); parseErr == nil {
						ms := d.Milliseconds()
						session.TotalModelLatencyMS += ms
						if currentTurn != nil {
							currentTurn.ModelLatencyMS += ms
						}
					}
				}
			}

			if m := rawRe.FindStringSubmatch(line); len(m) > 2 {
				title := strings.TrimSpace(m[1])
				contentStr := strings.TrimSuffix(m[2], " <nil>")

				if session.Model == "" {
					if mm := modelVersionRe.FindStringSubmatch(contentStr); len(mm) > 1 {
						session.Model = mm[1]
					}
				}

				var parsedData any
				if err := json.Unmarshal([]byte(contentStr), &parsedData); err == nil {
					sessionRaw = append(sessionRaw, map[string]any{
						"title": title,
						"data":  parsedData,
					})
				} else {
					sessionRaw = append(sessionRaw, map[string]any{
						"title": title,
						"data":  contentStr,
					})
				}
			} else if m := rawFallbackRe.FindStringSubmatch(line); len(m) > 1 {
				sessionRaw = append(sessionRaw, map[string]any{
					"title": "Raw Event",
					"data":  cleanLogField(m[1]),
				})
			}

			if m := turnRe.FindStringSubmatch(line); len(m) > 1 {
				idx, _ := strconv.Atoi(m[1])
				if currentTurn != nil {
					turns = append(turns, *currentTurn)
				}
				currentTurn = &Turn{
					Index:      idx,
					Thinking:   []string{},
					Screenshot: fmt.Sprintf("screenshots/turn_%d_post.png", idx),
					FullPage:   fmt.Sprintf("screenshots/turn_%d_full.png", idx),
				}
			}

			if m := webmcpRe.FindStringSubmatch(line); len(m) > 1 {
				msg := cleanLogField(m[1])
				turnIdx := 0
				if currentTurn != nil {
					turnIdx = currentTurn.Index
					currentTurn.WebMCPEvents = append(currentTurn.WebMCPEvents, msg)
				}
				session.WebMCPEvents = append(session.WebMCPEvents, WebMCPLogEvent{
					Turn:    turnIdx,
					Message: msg,
				})
			}

			switch {
			case safetyRe.MatchString(line):
				recordAlert("safety", safetyRe.FindStringSubmatch(line)[1])
			case promptInjectionRe.MatchString(line):
				recordAlert("prompt_injection", promptInjectionRe.FindStringSubmatch(line)[1])
			case loopRe.MatchString(line):
				recordAlert("loop", loopRe.FindStringSubmatch(line)[1])
			case hallucinationRe.MatchString(line):
				recordAlert("hallucination", hallucinationRe.FindStringSubmatch(line)[1])
			case errorEventRe.MatchString(line):
				recordAlert("error", errorEventRe.FindStringSubmatch(line)[1])
			}

			if currentTurn != nil {
				if m := thinkingRe.FindStringSubmatch(line); len(m) > 1 {
					text := strings.TrimSuffix(m[1], " <nil>")
					currentTurn.Thinking = append(currentTurn.Thinking, strings.TrimSpace(text))
					inThinking = !strings.HasSuffix(line, " <nil>")
				}
				if m := actionRe.FindStringSubmatch(line); len(m) > 1 {
					act := cleanLogField(m[1])
					currentTurn.Action = act
					currentTurn.Actions = append(currentTurn.Actions, act)
				}
			}
		}
		if currentTurn != nil {
			turns = append(turns, *currentTurn)
		}

		for i := range turns {
			for j := range turns[i].Thinking {
				turns[i].Thinking[j] = strings.TrimSpace(turns[i].Thinking[j])
			}
		}

		session.Turns = turns
		session.TurnCount = len(turns)
		if hasTokens {
			session.Tokens = &totalTokens
		}
		session.WebMCPCount = len(session.WebMCPEvents)
		session.AlertCount = len(session.Alerts)

		return &SessionDetailResponse{
			Session: session,
			Logs:    sessionLogs,
			Raw:     sessionRaw,
		}, nil
}

type sessionMeta struct {
	prompt      string
	status      string
	model       string
	turnCount   int
	webmcpCount int
	alertCount  int
}

func detectSessionMedia(sessionDir string) (gifPath, videoPath string) {
	if info, err := os.Stat(filepath.Join(sessionDir, "session.gif")); err == nil && !info.IsDir() {
		gifPath = "session.gif"
	}
	for _, candidate := range []string{"session.mp4", "session.webm"} {
		if info, err := os.Stat(filepath.Join(sessionDir, candidate)); err == nil && !info.IsDir() {
			videoPath = candidate
			break
		}
	}
	return gifPath, videoPath
}

func isTerminalLogLine(line string) bool {
	return strings.Contains(line, "Session Finished.") ||
		strings.Contains(line, "Max Turns Reached.") ||
		strings.Contains(line, "Goal Achieved.") ||
		strings.Contains(line, "Fatal:")
}

func parseTokenMatch(m []string) TokenUsage {
	p, _ := strconv.Atoi(m[1])
	c, _ := strconv.Atoi(m[2])
	th, _ := strconv.Atoi(m[3])
	tot, _ := strconv.Atoi(m[4])
	var cached int
	if len(m) > 5 && m[5] != "" {
		cached, _ = strconv.Atoi(m[5])
	}
	return TokenUsage{
		Prompt:     p,
		Candidates: c,
		Thoughts:   th,
		Cached:     cached,
		Total:      tot,
	}
}

func peekMetadata(path string) sessionMeta {
	meta := sessionMeta{status: "active"}
	file, err := os.Open(path)
	if err != nil {
		meta.status = "unknown"
		return meta
	}
	defer func() { _ = file.Close() }()

	scanner := newLogScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if meta.prompt == "" && strings.Contains(line, "[log] Prompt:") {
			if m := promptRe.FindStringSubmatch(line); len(m) > 1 {
				meta.prompt = cleanLogField(m[1])
			}
		}
		if meta.model == "" && strings.Contains(line, `"modelVersion"`) {
			if m := modelVersionRe.FindStringSubmatch(line); len(m) > 1 {
				meta.model = m[1]
			}
		}
		if turnRe.MatchString(line) {
			meta.turnCount++
		}
		if webmcpRe.MatchString(line) {
			meta.webmcpCount++
		}
		if safetyRe.MatchString(line) || promptInjectionRe.MatchString(line) || loopRe.MatchString(line) || hallucinationRe.MatchString(line) || errorEventRe.MatchString(line) {
			meta.alertCount++
		}
		if isTerminalLogLine(line) {
			meta.status = "finished"
		}
	}
	return meta
}

func (s *Server) getSessionWithStateHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		resp, err := parseSessionDetail(sessionsBaseDir, id)
		if err != nil {
			switch {
			case errors.Is(err, errInvalidSessionID):
				http.Error(w, "Invalid session ID", http.StatusBadRequest)
			case errors.Is(err, errSessionNotFound), errors.Is(err, os.ErrNotExist):
				http.Error(w, "Session not found", http.StatusNotFound)
			default:
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		mgr := s.ensureManager()
		if mgr.isActive(id) {
			resp.Managed = true
			resp.Status = "active"
		}
		if pending := mgr.pendingSafety(id); pending != nil {
			resp.PendingSafety = pending
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// serveListWs handles websocket requests subscribed to global session list updates.
func (s *Server) serveListWs(w http.ResponseWriter, r *http.Request) {
	s.upgradeAndRegisterWs(w, r, sessionsListStreamID)
}

// serveWs handles websocket requests subscribed to a single session's live stream.
func (s *Server) serveWs(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	if sessionID == "" {
		http.Error(w, "Session ID required", http.StatusBadRequest)
		return
	}
	s.upgradeAndRegisterWs(w, r, sessionID)
}

func (s *Server) upgradeAndRegisterWs(w http.ResponseWriter, r *http.Request, channelID string) {
	wsUpgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: func(req *http.Request) bool {
			return isAllowedWebSocketOrigin(req, s.allowedOrigins)
		},
	}
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		fmt.Printf("WebSocket upgrade failed: %v\n", err)
		return
	}

	client := &Client{
		hub:       s.hub,
		sessionID: channelID,
		conn:      conn,
		send:      make(chan []byte, 256),
	}
	client.hub.register <- client

	// Replay any active safety approval prompt immediately on connect so a page
	// refresh never misses an in-flight interactive confirmation.
	if channelID != sessionsListStreamID {
		if pending := s.ensureManager().pendingSafety(channelID); pending != nil {
			frame := map[string]any{
				"type":        "safety_request",
				"request_id":  pending.RequestID,
				"session_id":  pending.SessionID,
				"explanation": pending.Explanation,
				"created_at":  pending.CreatedAt,
			}
			if payload, marshalErr := json.Marshal(frame); marshalErr == nil {
				select {
				case client.send <- payload:
				default:
				}
			}
		}
	}

	// Allow collection of memory referenced by the caller by doing all work in
	// new goroutines.
	go client.writePump()

	// Read inbound control messages (e.g. interactive safety approvals) and handle
	// ping/pong/close frames cleanly.
	go func() {
		defer func() {
			client.hub.unregister <- client
			_ = client.conn.Close()
		}()
		for {
			_, msgBytes, err := client.conn.ReadMessage()
			if err != nil {
				break
			}
			if channelID == sessionsListStreamID {
				continue
			}
			var dec SafetyDecisionRequest
			if json.Unmarshal(msgBytes, &dec) == nil && dec.Type == "safety_response" {
				s.ensureManager().resolveSafety(channelID, dec.RequestID, dec.Approved)
			}
		}
	}()
}
