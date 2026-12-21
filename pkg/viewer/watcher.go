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
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const defaultWatchInterval = 500 * time.Millisecond

// SessionWatcher monitors the sessions directory on disk and pushes live
// updates over the WebSocket Hub so standalone session-viewer instances
// auto-refresh concurrent CLI, TUI, or benchmark runs.
type SessionWatcher struct {
	sessionsBaseDir string
	hub             *Hub
	interval        time.Duration
}

// NewSessionWatcher constructs a watcher polling sessionsBaseDir at interval
// whenever at least one WebSocket client is subscribed.
func NewSessionWatcher(sessionsBaseDir string, hub *Hub, interval time.Duration) *SessionWatcher {
	if interval <= 0 {
		interval = defaultWatchInterval
	}
	return &SessionWatcher{
		sessionsBaseDir: sessionsBaseDir,
		hub:             hub,
		interval:        interval,
	}
}

// Run loops until ctx is cancelled, emitting sessions_updated and
// session_snapshot messages whenever on-disk state changes for subscribed
// channels.
func (w *SessionWatcher) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	var lastListFP string
	hasListBaseline := false
	sessionFPs := make(map[string]string)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			active := w.hub.ActiveSessionIDs()
			if len(active) == 0 {
				lastListFP = ""
				hasListBaseline = false
				clear(sessionFPs)
				continue
			}

			activeSet := make(map[string]bool, len(active))
			for _, id := range active {
				activeSet[id] = true
			}

			// Drop cached fingerprints for unsubscribed session channels.
			for id := range sessionFPs {
				if !activeSet[id] {
					delete(sessionFPs, id)
				}
			}

			if activeSet[sessionsListStreamID] {
				fp := fingerprintSessionsDir(w.sessionsBaseDir)
				if !hasListBaseline {
					lastListFP = fp
					hasListBaseline = true
				} else if fp != lastListFP {
					lastListFP = fp
					if sessions, err := listSessions(w.sessionsBaseDir); err == nil {
						payload, err := json.Marshal(map[string]any{
							"type":     "sessions_updated",
							"sessions": sessions,
						})
						if err == nil {
							w.broadcast(ctx, sessionsListStreamID, payload)
						}
					}
				}
			} else {
				lastListFP = ""
				hasListBaseline = false
			}

			for _, id := range active {
				if id == sessionsListStreamID {
					continue
				}
				fp := fingerprintSession(w.sessionsBaseDir, id)
				prev, seen := sessionFPs[id]
				if !seen {
					sessionFPs[id] = fp
					continue
				}
				if fp == prev {
					continue
				}
				sessionFPs[id] = fp
				detail, err := parseSessionDetail(w.sessionsBaseDir, id)
				if err != nil {
					continue
				}
				payload, err := json.Marshal(map[string]any{
					"type":    "session_snapshot",
					"session": detail,
				})
				if err == nil {
					w.broadcast(ctx, id, payload)
				}
			}
		}
	}
}

func (w *SessionWatcher) broadcast(ctx context.Context, sessionID string, payload []byte) {
	select {
	case w.hub.Broadcast <- BroadcastMessage{SessionID: sessionID, Payload: payload}:
	case <-ctx.Done():
	}
}

func fingerprintSessionsDir(sessionsBaseDir string) string {
	entries, err := os.ReadDir(sessionsBaseDir)
	if err != nil {
		return ""
	}
	parts := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		logPath := filepath.Join(sessionsBaseDir, entry.Name(), "session.log")
		info, err := os.Stat(logPath)
		if err != nil {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s:%d:%d", entry.Name(), info.Size(), info.ModTime().UnixNano()))
	}
	sort.Strings(parts)
	return strings.Join(parts, "|")
}

func fingerprintSession(sessionsBaseDir, id string) string {
	var b strings.Builder
	logPath := filepath.Join(sessionsBaseDir, id, "session.log")
	if info, err := os.Stat(logPath); err == nil {
		fmt.Fprintf(&b, "log:%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	for _, media := range []string{"session.gif", "session.mp4", "session.webm"} {
		if info, err := os.Stat(filepath.Join(sessionsBaseDir, id, media)); err == nil && !info.IsDir() {
			fmt.Fprintf(&b, "|%s:%d:%d", media, info.Size(), info.ModTime().UnixNano())
		}
	}
	shotsDir := filepath.Join(sessionsBaseDir, id, "screenshots")
	if entries, err := os.ReadDir(shotsDir); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if info, err := e.Info(); err == nil {
				names = append(names, fmt.Sprintf("%s:%d:%d", e.Name(), info.Size(), info.ModTime().UnixNano()))
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			b.WriteString("|shots:")
			b.WriteString(strings.Join(names, ","))
		}
	}
	return b.String()
}
