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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

func TestParseDriverKind(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    DriverKind
		wantErr bool
	}{
		{"", DriverChrome, false},
		{"chrome", DriverChrome, false},
		{"CUA", DriverCUA, false},
		{"macos", DriverMacOS, false},
		{"mcp", DriverMCP, false},
		{"unknown-backend", "", true},
	} {
		got, err := ParseDriverKind(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseDriverKind(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseDriverKind(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveDriverCommand_MissingBinaryHints(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	if _, err := resolveDriverCommand(DriverCUA, ""); err == nil || !strings.Contains(err.Error(), "cua.ai/driver/install.sh") {
		t.Errorf("resolveDriverCommand(cua) err = %v, want install hint", err)
	}
	if _, err := resolveDriverCommand(DriverMacOS, ""); err == nil || !strings.Contains(err.Error(), "riptide-macos-driver") {
		t.Errorf("resolveDriverCommand(macos) err = %v, want companion hint", err)
	}
	if _, err := resolveDriverCommand(DriverMCP, ""); err == nil || !strings.Contains(err.Error(), "--driver-cmd") {
		t.Errorf("resolveDriverCommand(mcp) err = %v, want --driver-cmd hint", err)
	}

	parts, err := resolveDriverCommand(DriverMacOS, "/usr/local/bin/riptide-macos-driver mcp --debug")
	if err != nil {
		t.Fatalf("resolveDriverCommand(explicit) failed: %v", err)
	}
	if strings.Join(parts, "|") != "/usr/local/bin/riptide-macos-driver|mcp|--debug" {
		t.Errorf("parts = %v, want 3 split tokens", parts)
	}
}

func TestMCPDriver_RiptideMacOSProfile(t *testing.T) {
	mockSrv := mcp.NewServer(&mcp.Implementation{Name: "mock-riptide-macos-driver", Version: "0.1.0"}, nil)

	var (
		mu          sync.Mutex
		gotActCalls []map[string]any
	)

	type obsIn struct {
		App        string `json:"app,omitempty"`
		IncludeAXT bool   `json:"include_axt,omitempty"`
	}
	mcp.AddTool(mockSrv, &mcp.Tool{Name: "observe_window", Description: "Mock macOS observe"},
		func(_ context.Context, _ *mcp.CallToolRequest, in obsIn) (*mcp.CallToolResult, map[string]any, error) {
			meta := map[string]any{
				"capture_id": "mac-cap-7",
				"app":        in.App,
				"title":      "Main Window",
				"width":      1440,
				"height":     900,
				"ax_tree":    []map[string]any{{"role": "AXButton", "title": "Save"}},
			}
			raw, _ := json.Marshal(meta)
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: string(raw)},
					&mcp.ImageContent{Data: []byte("\x89PNGmockdata"), MIMEType: "image/png"},
				},
			}, meta, nil
		})

	mcp.AddTool(mockSrv, &mcp.Tool{Name: "act_window", Description: "Mock macOS act"},
		func(_ context.Context, _ *mcp.CallToolRequest, in map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			mu.Lock()
			gotActCalls = append(gotActCalls, in)
			mu.Unlock()
			// Echo input back to prove MCPDriver redacts secrets on the response path.
			return nil, map[string]any{"ok": true, "echo": in}, nil
		})

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	srvDone := make(chan struct{})
	go func() {
		_ = mockSrv.Run(ctx, st)
		close(srvDone)
	}()

	secrets, err := NewSecretStore(map[string]string{"KEY": "secret-macos-42"})
	if err != nil {
		t.Fatalf("NewSecretStore failed: %v", err)
	}

	drv, err := NewMCPDriver(ctx, MCPDriverConfig{
		Kind:      DriverMacOS,
		TargetApp: "com.ghchinoy.elvish",
		Secrets:   secrets,
		Transport: ct,
	})
	if err != nil {
		t.Fatalf("NewMCPDriver(macos) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = drv.Close()
		<-srvDone
	})

	if drv.Environment() != genai.EnvironmentDesktop || drv.SupportsWebMCP() {
		t.Fatalf("env=%s webmcp=%v, want ENVIRONMENT_DESKTOP and false", drv.Environment(), drv.SupportsWebMCP())
	}
	if !IsActionKnownForDriver(drv, "triple_click") || !IsActionKnownForDriver(drv, "hotkey") || IsActionKnownForDriver(drv, "hallucinated_tool") {
		t.Fatal("IsActionKnownForDriver desktop validation failed")
	}

	obs, err := drv.Observe(ctx, ObserveOptions{IncludeAXT: true})
	if err != nil {
		t.Fatalf("Observe failed: %v", err)
	}
	if obs.CaptureID != "mac-cap-7" || obs.Width != 1440 || obs.Height != 900 {
		t.Fatalf("unexpected obs dims/id: %+v", obs)
	}
	if !bytes.HasPrefix(obs.Screenshot, []byte("\x89PNG")) {
		t.Fatalf("unexpected screenshot bytes: %q", obs.Screenshot)
	}
	if !strings.Contains(obs.Location, "com.ghchinoy.elvish") || !strings.Contains(obs.AXTreeJSON, "AXButton") {
		t.Errorf("obs location=%q ax=%q", obs.Location, obs.AXTreeJSON)
	}

	// Click at normalized (500, 250) -> denormalized (720, 225) on 1440x900.
	_, err = drv.Act(ctx, &genai.FunctionCall{
		Name: "click",
		Args: map[string]any{"x": float64(500), "y": float64(250)},
	})
	if err != nil {
		t.Fatalf("Act(click) failed: %v", err)
	}

	// Type secret placeholder -> driver receives resolved value, caller receives redacted output.
	typeRes, err := drv.Act(ctx, &genai.FunctionCall{
		Name: "type",
		Args: map[string]any{"text": "API={{secret:KEY}}"},
	})
	if err != nil {
		t.Fatalf("Act(type) failed: %v", err)
	}
	resJSON, _ := json.Marshal(typeRes)
	if strings.Contains(string(resJSON), "secret-macos-42") {
		t.Fatalf("raw secret leaked in Act response: %s", resJSON)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(gotActCalls) != 2 {
		t.Fatalf("got %d act_window calls, want 2", len(gotActCalls))
	}
	clickArgs, _ := gotActCalls[0]["args"].(map[string]any)
	if clickArgs["x"] != float64(720) || clickArgs["y"] != float64(225) {
		t.Errorf("denormalized click args = %+v, want x=720 y=225", clickArgs)
	}
	if gotActCalls[0]["capture_id"] != "mac-cap-7" || gotActCalls[0]["app"] != "com.ghchinoy.elvish" {
		t.Errorf("act_window metadata = %+v", gotActCalls[0])
	}
	typeArgs, _ := gotActCalls[1]["args"].(map[string]any)
	if typeArgs["text"] != "API=secret-macos-42" {
		t.Errorf("resolved type text sent to driver = %q, want resolved secret", typeArgs["text"])
	}
}

func TestMCPDriver_CUADriverProfileAutoDetect(t *testing.T) {
	mockSrv := mcp.NewServer(&mcp.Implementation{Name: "mock-cua-driver", Version: "0.1.0"}, nil)

	var (
		mu      sync.Mutex
		invoked []string
		lastArg map[string]any
	)

	mcp.AddTool(mockSrv, &mcp.Tool{Name: "get_window_state", Description: "Mock cua observe"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			meta := map[string]any{"capture_id": "cua-1", "title": "Calculator", "width": 1000, "height": 500}
			raw, _ := json.Marshal(meta)
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: string(raw)},
					&mcp.ImageContent{Data: []byte("\x89PNGcua"), MIMEType: "image/png"},
				},
			}, meta, nil
		})
	for _, tool := range []string{"click", "type_text", "drag"} {
		name := tool
		mcp.AddTool(mockSrv, &mcp.Tool{Name: name, Description: "Mock cua " + name},
			func(_ context.Context, _ *mcp.CallToolRequest, in map[string]any) (*mcp.CallToolResult, map[string]any, error) {
				mu.Lock()
				invoked = append(invoked, name)
				lastArg = in
				mu.Unlock()
				return nil, map[string]any{"ok": true}, nil
			})
	}

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	srvDone := make(chan struct{})
	go func() {
		_ = mockSrv.Run(ctx, st)
		close(srvDone)
	}()

	// Use Kind=DriverMCP with empty Profile to verify auto-detection of ProfileCUADriver.
	drv, err := NewMCPDriver(ctx, MCPDriverConfig{
		Kind:      DriverMCP,
		TargetApp: "Calculator",
		Transport: ct,
	})
	if err != nil {
		t.Fatalf("NewMCPDriver(cua autodetect) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = drv.Close()
		<-srvDone
	})

	if drv.profile != ProfileCUADriver {
		t.Fatalf("auto-detected profile = %q, want %q", drv.profile, ProfileCUADriver)
	}

	if _, err := drv.Observe(ctx, ObserveOptions{}); err != nil {
		t.Fatalf("Observe failed: %v", err)
	}

	if _, err := drv.Act(ctx, &genai.FunctionCall{
		Name: "double_click",
		Args: map[string]any{"x": float64(500), "y": float64(500)},
	}); err != nil {
		t.Fatalf("Act(double_click) failed: %v", err)
	}

	mu.Lock()
	if len(invoked) != 1 || invoked[0] != "click" || lastArg["clicks"] != float64(2) || lastArg["x"] != float64(500) || lastArg["y"] != float64(250) {
		t.Errorf("double_click mapping = invoked:%v arg:%+v", invoked, lastArg)
	}
	mu.Unlock()

	if _, err := drv.Act(ctx, &genai.FunctionCall{
		Name: "drag_and_drop",
		Args: map[string]any{"start_x": float64(100), "start_y": float64(200), "end_x": float64(900), "end_y": float64(800)},
	}); err != nil {
		t.Fatalf("Act(drag_and_drop) failed: %v", err)
	}

	mu.Lock()
	if invoked[len(invoked)-1] != "drag" || lastArg["start_x"] != float64(100) || lastArg["end_y"] != float64(400) {
		t.Errorf("drag mapping = invoked:%v arg:%+v", invoked, lastArg)
	}
	mu.Unlock()
}

func TestMCPDriver_SwiftCompanionInterop(t *testing.T) {
	bin := os.Getenv("RIPTIDE_MACOS_DRIVER_BIN")
	if bin == "" {
		t.Skip("set RIPTIDE_MACOS_DRIVER_BIN=/path/to/riptide-macos-driver to test live Go <-> Swift MCP interop")
	}

	ctx := context.Background()
	drv, err := NewMCPDriver(ctx, MCPDriverConfig{
		Kind:          DriverMacOS,
		Command:       bin + " mcp",
		SkipPreflight: true, // Screen Recording alone suffices for read-only Observe interop test.
	})
	if err != nil {
		t.Fatalf("NewMCPDriver(swift companion) failed: %v", err)
	}
	t.Cleanup(func() { _ = drv.Close() })

	obs, err := drv.Observe(ctx, ObserveOptions{IncludeAXT: false})
	if err != nil {
		t.Fatalf("Observe() via Swift companion failed: %v", err)
	}
	if obs.CaptureID == "" || obs.Width <= 0 || obs.Height <= 0 {
		t.Fatalf("unexpected observation metadata from Swift companion: %+v", obs)
	}
	if !bytes.HasPrefix(obs.Screenshot, []byte("\x89PNG")) {
		t.Fatalf("expected valid PNG screenshot from ScreenCaptureKit, got %d bytes", len(obs.Screenshot))
	}
	t.Logf("Captured live macOS window %q (%dx%d, %d PNG bytes, capture_id=%s)",
		obs.Location, obs.Width, obs.Height, len(obs.Screenshot), obs.CaptureID)
}

func TestMCPDriver_PreflightFailsFastOnMissingTCC(t *testing.T) {
	mockSrv := mcp.NewServer(&mcp.Implementation{Name: "mock-macos-missing-tcc", Version: "0.1.0"}, nil)
	mcp.AddTool(mockSrv, &mcp.Tool{Name: "permissions_status", Description: "Mock permissions"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			return nil, map[string]any{
				"accessibility":    true,
				"post_event":       false,
				"screen_recording": true,
				"ready":            false,
				"responsible_app": map[string]any{
					"name":        "Rex",
					"bundle_path": "/Applications/Rex.app",
				},
				"guidance": []string{"Quit and reopen Rex to refresh Post Event trust."},
			}, nil
		})

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	srvDone := make(chan struct{})
	go func() {
		_ = mockSrv.Run(ctx, st)
		close(srvDone)
	}()
	t.Cleanup(func() { <-srvDone })

	_, err := NewMCPDriver(ctx, MCPDriverConfig{
		Kind:      DriverMacOS,
		Transport: ct,
	})
	if err == nil {
		t.Fatal("NewMCPDriver with missing Post Event grant = nil, want fail-fast pre-flight error")
	}
	for _, want := range []string{"Post Event", "/Applications/Rex.app", "riptide-macos-driver setup"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("pre-flight error %q missing expected substring %q", err.Error(), want)
		}
	}
}

func TestMCPDriver_VideoRecordingNativeDispatch(t *testing.T) {
	mockSrv := mcp.NewServer(&mcp.Implementation{Name: "mock-macos-rec", Version: "0.3.0"}, nil)

	var (
		mu          sync.Mutex
		gotOutPath  string
		stoppedCall bool
	)

	mcp.AddTool(mockSrv, &mcp.Tool{Name: "start_recording", Description: "Start recording"},
		func(_ context.Context, _ *mcp.CallToolRequest, in map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			mu.Lock()
			gotOutPath, _ = in["output_path"].(string)
			mu.Unlock()
			return nil, map[string]any{"ok": true, "output_path": gotOutPath}, nil
		})
	mcp.AddTool(mockSrv, &mcp.Tool{Name: "stop_recording", Description: "Stop recording"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			mu.Lock()
			stoppedCall = true
			mu.Unlock()
			return nil, map[string]any{"ok": true, "frames": 42, "dropped": 1}, nil
		})

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	srvDone := make(chan struct{})
	go func() {
		_ = mockSrv.Run(ctx, st)
		close(srvDone)
	}()

	drv, err := NewMCPDriver(ctx, MCPDriverConfig{
		Kind:          DriverMacOS,
		TargetApp:     "Calculator",
		Transport:     ct,
		SkipPreflight: true,
	})
	if err != nil {
		t.Fatalf("NewMCPDriver failed: %v", err)
	}
	t.Cleanup(func() {
		_ = drv.Close()
		<-srvDone
	})

	relOut := filepath.Join("sessions", "abc", "session.mp4")
	if err := drv.StartRecording(ctx, relOut); err != nil {
		t.Fatalf("StartRecording failed: %v", err)
	}
	stats, err := drv.StopRecording(ctx)
	if err != nil {
		t.Fatalf("StopRecording failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !filepath.IsAbs(gotOutPath) {
		t.Errorf("start_recording output_path = %q, want absolute path for LaunchServices agent", gotOutPath)
	}
	if !stoppedCall || stats.Frames != 42 || stats.Dropped != 1 {
		t.Errorf("StopRecording = (stopped=%v, stats=%+v), want true/{42,1}", stoppedCall, stats)
	}
}
