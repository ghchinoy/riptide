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

package mcpserver

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

var turnProgressRe = regexp.MustCompile(`(?i)\bTurn\s+(\d+)\s*/\s*(\d+)`)

type runSessionFunc func(
	ctx context.Context,
	client *genai.Client,
	sessionsDir, sessionID, prompt string,
	observer computer.Observer,
	safetyHandler computer.SafetyHandler,
	opts computer.RunOptions,
) error

// asyncRun tracks an in-flight or recently completed background riptide_run
// session launched with async=true.
type asyncRun struct {
	sessionID string
	cancel    context.CancelFunc
	done      chan struct{}

	mu     sync.Mutex
	status string // "running", "finished", "failed"
	errMsg string
}

func (r *asyncRun) snapshot() (status, errMsg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status, r.errMsg
}

func (r *asyncRun) finish(err error, secrets *computer.SecretStore) {
	r.mu.Lock()
	if err != nil {
		r.status = "failed"
		r.errMsg = secrets.RedactString(err.Error())
	} else {
		r.status = "finished"
	}
	r.mu.Unlock()
	close(r.done)
}

// newProgressObserver builds a computer.Observer that forwards turn milestones
// and key runtime events as MCP notifications/progress frames when the caller
// supplied a progressToken. All messages are secret-redacted and progress
// values are strictly non-decreasing.
func newProgressObserver(
	ctx context.Context,
	req *mcp.CallToolRequest,
	maxTurns int,
	secrets *computer.SecretStore,
) computer.Observer {
	if req == nil || req.Session == nil || req.Params == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	if maxTurns <= 0 {
		maxTurns = 20
	}

	var mu sync.Mutex
	progress := 0.0
	total := float64(maxTurns)

	return func(ev computer.Event) {
		switch ev.Type {
		case computer.EventStatus,
			computer.EventAction,
			computer.EventWebMCP,
			computer.EventInvariant,
			computer.EventVerification,
			computer.EventError:
		default:
			return
		}

		msg := strings.TrimSpace(secrets.RedactString(ev.Message))
		if msg == "" {
			return
		}

		mu.Lock()
		if ev.Type == computer.EventStatus {
			if m := turnProgressRe.FindStringSubmatch(msg); len(m) == 3 {
				if cur, err := strconv.Atoi(m[1]); err == nil && float64(cur) > progress {
					progress = float64(cur)
				}
				if tot, err := strconv.Atoi(m[2]); err == nil && tot > 0 {
					total = float64(tot)
				}
			} else if strings.Contains(strings.ToLower(msg), "finished") && progress < total {
				progress = total
			} else {
				progress += 0.01
			}
		} else {
			progress += 0.01
			if progress > total {
				total = progress
			}
		}
		curProgress := progress
		curTotal := total
		mu.Unlock()

		notifyCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_ = req.Session.NotifyProgress(notifyCtx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      curProgress,
			Total:         curTotal,
			Message:       fmt.Sprintf("[%s] %s", ev.Type, msg),
		})
	}
}

// newSessionLogObserver writes redacted computer.Event records directly to w in
// Riptide's canonical session.log format without mutating global log.SetOutput,
// making concurrent async=true runs completely race-free.
func newSessionLogObserver(w io.Writer, secrets *computer.SecretStore) computer.Observer {
	if w == nil {
		return nil
	}
	var mu sync.Mutex
	return func(ev computer.Event) {
		msg := secrets.RedactString(ev.Message)
		line := fmt.Sprintf("%s [%s] %s\n", time.Now().Format("2006/01/02 15:04:05"), ev.Type, msg)
		mu.Lock()
		_, _ = io.WriteString(w, line)
		mu.Unlock()
	}
}

func combineObservers(observers ...computer.Observer) computer.Observer {
	var active []computer.Observer
	for _, obs := range observers {
		if obs != nil {
			active = append(active, obs)
		}
	}
	if len(active) == 0 {
		return nil
	}
	return func(ev computer.Event) {
		for _, obs := range active {
			obs(ev)
		}
	}
}
