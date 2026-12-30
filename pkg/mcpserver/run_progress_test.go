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
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

func connectInMemoryWithProgress(
	t *testing.T,
	srv *Server,
	onProgress func(*mcp.ProgressNotificationParams),
) *mcp.ClientSession {
	t.Helper()
	t.Cleanup(srv.Close)

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	serverDone := make(chan error, 1)
	go func() {
		serverDone <- srv.MCPServer().Run(ctx, st)
	}()

	var opts *mcp.ClientOptions
	if onProgress != nil {
		opts = &mcp.ClientOptions{
			ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
				onProgress(req.Params)
			},
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "progress-test-client", Version: "1.0.0"}, opts)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		<-serverDone
	})
	return cs
}

func TestRiptideRun_EmitsPerTurnProgressNotifications(t *testing.T) {
	const rawSecret = "progress-secret-token-888"
	t.Setenv("TEST_PROGRESS_SECRET", rawSecret)

	srv, err := New(Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   t.TempDir(),
		GoogleProject: "test-project",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	srv.newGenAIClient = func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
		return nil, nil
	}
	srv.runSession = func(_ context.Context, _ *genai.Client, _, _, _ string, obs computer.Observer, _ computer.SafetyHandler, _ computer.RunOptions) error {
		if obs == nil {
			t.Error("expected non-nil progress observer when progressToken is set")
			return nil
		}
		obs(computer.Event{Type: computer.EventStatus, Message: "Turn 1/5: Sending request..."})
		obs(computer.Event{Type: computer.EventAction, Message: "Tool Call: type with " + rawSecret})
		obs(computer.Event{Type: computer.EventStatus, Message: "Turn 2/5: Sending request..."})
		obs(computer.Event{Type: computer.EventStatus, Message: "Session Finished."})
		return nil
	}

	var mu sync.Mutex
	var notes []*mcp.ProgressNotificationParams
	cs := connectInMemoryWithProgress(t, srv, func(p *mcp.ProgressNotificationParams) {
		mu.Lock()
		copied := *p
		notes = append(notes, &copied)
		mu.Unlock()
	})

	params := &mcp.CallToolParams{
		Name: "riptide_run",
		Arguments: map[string]any{
			"prompt":      "Verify progress notifications with {{secret:KEY}}",
			"max_turns":   5,
			"secret_envs": []string{"KEY=TEST_PROGRESS_SECRET"},
		},
	}
	params.SetProgressToken("tok-run-1")

	res, err := cs.CallTool(context.Background(), params)
	if err != nil || res.IsError {
		t.Fatalf("riptide_run failed: err=%v text=%q", err, extractJSONText(t, res))
	}

	mu.Lock()
	got := append([]*mcp.ProgressNotificationParams(nil), notes...)
	mu.Unlock()

	if len(got) < 4 {
		t.Fatalf("expected >= 4 progress notifications, got %d", len(got))
	}
	prev := -1.0
	for i, n := range got {
		if n.ProgressToken != "tok-run-1" {
			t.Errorf("note[%d].ProgressToken = %v, want tok-run-1", i, n.ProgressToken)
		}
		if n.Progress < prev {
			t.Errorf("progress went backwards at [%d]: %.2f < %.2f", i, n.Progress, prev)
		}
		prev = n.Progress
		if strings.Contains(n.Message, rawSecret) {
			t.Fatalf("raw secret leaked in progress notification: %q", n.Message)
		}
	}
	last := got[len(got)-1]
	if last.Progress != 5 || last.Total != 5 {
		t.Errorf("final progress = %.2f/%.2f, want 5/5", last.Progress, last.Total)
	}
}

func TestRiptideRun_AsyncLifecycleAndPolling(t *testing.T) {
	gate := make(chan struct{})
	srv, err := New(Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   t.TempDir(),
		GoogleProject: "test-project",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	srv.newGenAIClient = func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
		return nil, nil
	}
	srv.runSession = func(ctx context.Context, _ *genai.Client, _, _, _ string, obs computer.Observer, _ computer.SafetyHandler, _ computer.RunOptions) error {
		obs(computer.Event{Type: computer.EventStatus, Message: "Turn 1/3: Sending request..."})
		select {
		case <-gate:
			obs(computer.Event{Type: computer.EventStatus, Message: "Session Finished."})
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	cs := connectInMemoryWithProgress(t, srv, nil)

	// 1. Launch async run — returns immediately with status="running" and session_id.
	runRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_run",
		Arguments: map[string]any{
			"prompt":    "Run async test",
			"max_turns": 3,
			"async":     true,
		},
	})
	if err != nil || runRes.IsError {
		t.Fatalf("async riptide_run failed: err=%v text=%q", err, extractJSONText(t, runRes))
	}
	var runOut riptideRunOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, runRes)), &runOut); err != nil {
		t.Fatalf("Unmarshal(runOut): %v", err)
	}
	if runOut.SessionID == "" || runOut.Status != "running" {
		t.Fatalf("async runOut = %+v, want non-empty session_id and status=running", runOut)
	}

	// 2. Poll riptide_session_get while in-flight -> run_status="running", session.status="active".
	midRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "riptide_session_get",
		Arguments: map[string]any{"session_id": runOut.SessionID},
	})
	if err != nil || midRes.IsError {
		t.Fatalf("mid-run riptide_session_get failed: err=%v", err)
	}
	var midOut sessionGetOutput
	if err := json.Unmarshal([]byte(extractJSONText(t, midRes)), &midOut); err != nil {
		t.Fatalf("Unmarshal(midOut): %v", err)
	}
	if midOut.RunStatus != "running" || midOut.Session.Status != "active" {
		t.Errorf("mid-run status = (%q, %q), want (running, active)", midOut.RunStatus, midOut.Session.Status)
	}

	// 3. Release background run and wait for completion.
	close(gate)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pollRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "riptide_session_get",
			Arguments: map[string]any{"session_id": runOut.SessionID},
		})
		if err != nil || pollRes.IsError {
			t.Fatalf("poll riptide_session_get failed: err=%v", err)
		}
		var pollOut sessionGetOutput
		if err := json.Unmarshal([]byte(extractJSONText(t, pollRes)), &pollOut); err != nil {
			t.Fatalf("Unmarshal(pollOut): %v", err)
		}
		if pollOut.RunStatus == "finished" {
			if pollOut.Session.TurnCount != 1 {
				t.Errorf("finished session TurnCount = %d, want 1", pollOut.Session.TurnCount)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async riptide_run to transition to finished")
}

func TestRiptideRun_AsyncFailureRedactsSecretError(t *testing.T) {
	const rawSecret = "async-fail-secret-4242"
	t.Setenv("TEST_ASYNC_FAIL_SECRET", rawSecret)

	srv, err := New(Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   t.TempDir(),
		GoogleProject: "test-project",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	srv.newGenAIClient = func(context.Context, *genai.ClientConfig) (*genai.Client, error) {
		return nil, nil
	}
	srv.runSession = func(context.Context, *genai.Client, string, string, string, computer.Observer, computer.SafetyHandler, computer.RunOptions) error {
		return errors.New("upstream error containing " + rawSecret)
	}

	cs := connectInMemoryWithProgress(t, srv, nil)
	runRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "riptide_run",
		Arguments: map[string]any{
			"prompt":      "Fail async {{secret:KEY}}",
			"secret_envs": []string{"KEY=TEST_ASYNC_FAIL_SECRET"},
			"async":       true,
		},
	})
	if err != nil || runRes.IsError {
		t.Fatalf("async riptide_run launch failed: err=%v", err)
	}
	var runOut riptideRunOutput
	_ = json.Unmarshal([]byte(extractJSONText(t, runRes)), &runOut)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pollRes, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
			Name:      "riptide_session_get",
			Arguments: map[string]any{"session_id": runOut.SessionID},
		})
		if err != nil || pollRes.IsError {
			t.Fatalf("poll riptide_session_get failed: err=%v", err)
		}
		var pollOut sessionGetOutput
		_ = json.Unmarshal([]byte(extractJSONText(t, pollRes)), &pollOut)
		if pollOut.RunStatus == "failed" {
			if strings.Contains(pollOut.Error, rawSecret) {
				t.Fatalf("raw secret leaked in async failure error: %q", pollOut.Error)
			}
			if !strings.Contains(pollOut.Error, "upstream error") {
				t.Errorf("unexpected redacted error: %q", pollOut.Error)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("timed out waiting for async failure state")
}
