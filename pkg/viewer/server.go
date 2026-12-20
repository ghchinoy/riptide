package viewer

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ghchinoy/riptide/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/gorilla/websocket"
)

type Session struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Prompt    string    `json:"prompt"`
	LogPath   string    `json:"log_path"`
	Status    string    `json:"status"` // "active" or "finished"
	Turns     []Turn    `json:"turns,omitempty"`
}

type Turn struct {
	Index      int      `json:"index"`
	Thinking   []string `json:"thinking"`
	Action     string   `json:"action"`
	Screenshot string   `json:"screenshot"`
	FullPage   string   `json:"full_page"`
}

// Server represents the viewer HTTP server
type Server struct {
	port string
	hub  *Hub
}

// Global server instance
var defaultServer *Server

func init() {
	defaultServer = &Server{
		port: ":8083",
		hub:  NewHub(),
	}
	go defaultServer.hub.Run()
}

// Start initializes and runs the session viewer web server on the default port.
func Start(port string) error {
	if port != "" {
		defaultServer.port = port
	}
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
	r := s.routes(workDir)

	fmt.Printf("Session Viewer backend listening on %s\n", s.port)
	return http.ListenAndServe(s.port, r)
}

// routes constructs the chi HTTP router rooted at workDir (expecting
// sessions/ and frontend/dist/ beneath workDir).
func (s *Server) routes(workDir string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Content-Type"},
	}))

	sessionsBaseDir := filepath.Join(workDir, "sessions")
	spaIndex := filepath.Join(workDir, "frontend", "dist", "index.html")

	// Helper to serve the SPA index.
	serveSPA := func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, spaIndex)
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/sessions", listSessionsHandler(sessionsBaseDir))
		r.Get("/sessions/{id}", getSessionHandler(sessionsBaseDir))
		r.Get("/sessions/{id}/stream", s.serveWs) // WebSocket endpoint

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
			fs := http.StripPrefix(pathPrefix, http.FileServer(http.Dir(sessionsBaseDir)))
			fs.ServeHTTP(w, r)
			return
		}

		// If it's a directory (like a trailing slash URL) or doesn't exist, serve the SPA.
		serveSPA(w, r)
	})

	// Serve static assets.
	r.Handle("/assets/*", http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(workDir, "frontend", "dist", "assets")))))

	// SPA routing fallback for everything else (like the root /).
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api") {
			http.NotFound(w, r)
			return
		}
		serveSPA(w, r)
	})

	return r
}

func listSessionsHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries, err := os.ReadDir(sessionsBaseDir)
		if err != nil {
			if os.IsNotExist(err) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte("[]"))
				return
			}
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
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

			// Peek at the log to get the prompt.
			prompt, status := peekMetadata(logPath)

			sessions = append(sessions, Session{
				ID:        id,
				Timestamp: info.ModTime(),
				Prompt:    prompt,
				LogPath:   "session.log",
				Status:    status,
			})
		}
		// Sort by newest first.
		sort.Slice(sessions, func(i, j int) bool {
			return sessions[i].Timestamp.After(sessions[j].Timestamp)
		})

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sessions)
	}
}

func getSessionHandler(sessionsBaseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
			http.Error(w, "Invalid session ID", http.StatusBadRequest)
			return
		}
		logPath := filepath.Join(sessionsBaseDir, id, "session.log")

		if _, err := os.Stat(logPath); os.IsNotExist(err) {
			http.Error(w, "Session not found", http.StatusNotFound)
			return
		}

		session := Session{
			ID: id,
		}

		file, err := os.Open(logPath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer func() { _ = file.Close() }()

		var turns []Turn
		var currentTurn *Turn
		var sessionLogs []string
		var sessionRaw []map[string]any

		scanner := bufio.NewScanner(file)
		turnRe := regexp.MustCompile(`\[status\] Turn (\d+)/`)
		promptRe := regexp.MustCompile(`\[log\] Prompt: (.+)`)
		thinkingRe := regexp.MustCompile(`\[thinking\] (.+)`)
		actionRe := regexp.MustCompile(`\[action\] Tool Call: (.+)`)
		logRe := regexp.MustCompile(`\[log\] (.+)`)
		rawRe := regexp.MustCompile(`\[raw\] (.*?)\s*(\{.*\}|\[.*\]|&?\{.*)`)

		for scanner.Scan() {
			line := scanner.Text()

			if m := promptRe.FindStringSubmatch(line); len(m) > 1 {
				session.Prompt = strings.TrimSuffix(m[1], " <nil>")
			}

			if m := logRe.FindStringSubmatch(line); len(m) > 1 {
				// Don't duplicate the prompt log.
				if !strings.HasPrefix(m[1], "Prompt:") {
					sessionLogs = append(sessionLogs, strings.TrimSuffix(m[1], " <nil>"))
				}
			}

			if m := rawRe.FindStringSubmatch(line); len(m) > 2 {
				title := strings.TrimSpace(m[1])
				contentStr := strings.TrimSuffix(m[2], " <nil>")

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
			} else if m := regexp.MustCompile(`\[raw\] (.+)`).FindStringSubmatch(line); len(m) > 1 {
				sessionRaw = append(sessionRaw, map[string]any{
					"title": "Raw Event",
					"data":  strings.TrimSuffix(m[1], " <nil>"),
				})
			}

			if m := turnRe.FindStringSubmatch(line); len(m) > 1 {
				idx, _ := strconv_atoi(m[1])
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
			if currentTurn != nil {
				if m := thinkingRe.FindStringSubmatch(line); len(m) > 1 {
					currentTurn.Thinking = append(currentTurn.Thinking, strings.TrimSuffix(m[1], " <nil>"))
				}
				if m := actionRe.FindStringSubmatch(line); len(m) > 1 {
					currentTurn.Action = strings.TrimSuffix(m[1], " <nil>")
				}
			}
		}
		if currentTurn != nil {
			turns = append(turns, *currentTurn)
		}
		session.Turns = turns

		resp := struct {
			Session
			Logs []string         `json:"logs"`
			Raw  []map[string]any `json:"raw"`
		}{
			Session: session,
			Logs:    sessionLogs,
			Raw:     sessionRaw,
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func peekMetadata(path string) (string, string) {
	file, err := os.Open(path)
	if err != nil {
		return "", "unknown"
	}
	defer func() { _ = file.Close() }()

	prompt := ""
	status := "active"

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "[log] Prompt:") {
			if m := regexp.MustCompile(`\[log\] Prompt: (.+)`).FindStringSubmatch(line); len(m) > 1 {
				prompt = strings.TrimSuffix(m[1], " <nil>")
			}
		}
		if strings.Contains(line, "Session Finished.") ||
			strings.Contains(line, "Max Turns Reached.") ||
			strings.Contains(line, "Goal Achieved.") ||
			strings.Contains(line, "Fatal:") {
			status = "finished"
		}
	}
	return prompt, status
}

// Minimal helper to avoid importing strconv for one func
func strconv_atoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin: func(r *http.Request) bool {
		return true // allow CORS
	},
}

// serveWs handles websocket requests from the peer.
func (s *Server) serveWs(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "id")
	if sessionID == "" {
		http.Error(w, "Session ID required", http.StatusBadRequest)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		fmt.Printf("WebSocket upgrade failed: %v\n", err)
		return
	}

	client := &Client{
		hub:       s.hub,
		sessionID: sessionID,
		conn:      conn,
		send:      make(chan []byte, 256),
	}
	client.hub.register <- client

	// Allow collection of memory referenced by the caller by doing all work in
	// new goroutines.
	go client.writePump()

	// We don't need a readPump because the client only listens in this architecture,
	// but we must read from the connection to process ping/pong/close messages
	// so the connection doesn't silently die.
	go func() {
		defer func() {
			client.hub.unregister <- client
			client.conn.Close()
		}()
		for {
			_, _, err := client.conn.ReadMessage()
			if err != nil {
				break
			}
		}
	}()
}
