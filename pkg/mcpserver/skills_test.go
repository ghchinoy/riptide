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
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/mcpkit/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEmbeddedSkills_LoadedAndReadable(t *testing.T) {
	srv, cs := connectInMemory(t, Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
	})

	reg := srv.Skills()
	if reg == nil {
		t.Fatal("expected non-nil Skills() registry by default")
	}

	gotSkills := reg.Skills()
	wantNames := map[string]bool{
		"riptide-webmcp":             false,
		"riptide-gherkin-bdd":        false,
		"riptide-browser-driver":     false,
		"riptide-desktop-automation": false,
	}
	for _, s := range gotSkills {
		name, _ := s.Frontmatter["name"].(string)
		if _, ok := wantNames[name]; ok {
			wantNames[name] = true
		}
		if !skills.IsSkillResourceURI(s.URI) {
			t.Errorf("skill %q URI %q does not use skill:// scheme", name, s.URI)
		}
		if len(s.Resources) == 0 {
			t.Errorf("skill %q has no resources", name)
			continue
		}
		// Independently verify SHA-256 digest and byte size against embedded FS bytes.
		raw, err := fs.ReadFile(EmbeddedSkillsFS(), "skills/"+name+"/SKILL.md")
		if err != nil {
			t.Fatalf("fs.ReadFile(%q) failed: %v", name, err)
		}
		sum := sha256.Sum256(raw)
		wantDigest := "sha256:" + hex.EncodeToString(sum[:])
		if s.Resources[0].Digest != wantDigest {
			t.Errorf("skill %q digest = %q, want %q", name, s.Resources[0].Digest, wantDigest)
		}
		if s.Resources[0].Size != int64(len(raw)) {
			t.Errorf("skill %q size = %d, want %d", name, s.Resources[0].Size, len(raw))
		}
	}
	for name, seen := range wantNames {
		if !seen {
			t.Errorf("embedded skill %q was not loaded", name)
		}
	}

	// Verify skill:// resource is readable over MCP resources/read and exact bytes match.
	readRes, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{
		URI: "skill://riptide-webmcp/SKILL.md",
	})
	if err != nil {
		t.Fatalf("ReadResource(skill://riptide-webmcp/SKILL.md) failed: %v", err)
	}
	raw, err := fs.ReadFile(EmbeddedSkillsFS(), "skills/riptide-webmcp/SKILL.md")
	if err != nil {
		t.Fatalf("fs.ReadFile failed: %v", err)
	}
	if len(readRes.Contents) != 1 || readRes.Contents[0].Text != string(raw) {
		t.Errorf("ReadResource text did not match embedded SKILL.md verbatim")
	}

	// Verify unknown skill:// URI returns ResourceNotFound error.
	if _, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{
		URI: "skill://does-not-exist/SKILL.md",
	}); err == nil {
		t.Error("expected ReadResource on unknown skill:// URI to return an error")
	}
}

func TestDisableSkills(t *testing.T) {
	srv, err := New(Config{
		Mode:          ModeOrchestrator,
		SessionsDir:   t.TempDir(),
		DisableSkills: true,
	})
	if err != nil {
		t.Fatalf("New(DisableSkills=true) failed: %v", err)
	}
	defer srv.Close()
	if srv.Skills() != nil {
		t.Fatal("expected Skills() == nil when DisableSkills=true")
	}
}

func TestSEP2640_PaginationAndDirectoryReadOverHTTP(t *testing.T) {
	srv, err := New(Config{
		Mode:        ModeOrchestrator,
		SessionsDir: t.TempDir(),
		SkillsOptions: &skills.Options{
			Root:          "skills",
			DirectoryRead: true,
			PageSize:      2,
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer srv.Close()

	h := srv.HTTPHandler(HTTPConfig{DisableRateLimit: true})
	postRPC := func(payload string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-03-26")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /mcp status=%d body=%s", rec.Code, rec.Body.String())
		}
		rawBody := rec.Body.String()
		// Streamable HTTP may return JSON or SSE "data: {...}" lines.
		jsonLine := strings.TrimSpace(rawBody)
		for _, line := range strings.Split(rawBody, "\n") {
			if strings.HasPrefix(line, "data: ") {
				jsonLine = strings.TrimPrefix(line, "data: ")
				break
			}
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(jsonLine), &out); err != nil {
			t.Fatalf("decode RPC response %q: %v", rawBody, err)
		}
		return out
	}

	// 1. skills/list page 1 returns 2 skills + nextCursor.
	p1 := postRPC(`{"jsonrpc":"2.0","id":1,"method":"skills/list","params":{}}`)
	res1, _ := p1["result"].(map[string]any)
	skills1, _ := res1["skills"].([]any)
	nextCursor, _ := res1["nextCursor"].(string)
	if len(skills1) != 2 || nextCursor == "" {
		t.Fatalf("skills/list page 1 = (len=%d, nextCursor=%q), want len=2 and non-empty cursor; full=%+v", len(skills1), nextCursor, p1)
	}

	// 2. skills/list page 2 returns remaining 2 skills + empty nextCursor.
	p2 := postRPC(`{"jsonrpc":"2.0","id":2,"method":"skills/list","params":{"cursor":"` + nextCursor + `"}}`)
	res2, _ := p2["result"].(map[string]any)
	skills2, _ := res2["skills"].([]any)
	if len(skills2) != 2 || res2["nextCursor"] != nil {
		t.Fatalf("skills/list page 2 = (len=%d, nextCursor=%v), want len=2 and no nextCursor", len(skills2), res2["nextCursor"])
	}

	// 3. skills/get returns full frontmatter and resources.
	got := postRPC(`{"jsonrpc":"2.0","id":3,"method":"skills/get","params":{"uri":"skill://riptide-browser-driver/SKILL.md"}}`)
	gotRes, _ := got["result"].(map[string]any)
	skillObj, _ := gotRes["skill"].(map[string]any)
	fm, _ := skillObj["frontmatter"].(map[string]any)
	if fm["name"] != "riptide-browser-driver" {
		t.Errorf("skills/get frontmatter.name = %v, want riptide-browser-driver", fm["name"])
	}

	// 4. skills/get unknown URI returns JSON-RPC error.
	bad := postRPC(`{"jsonrpc":"2.0","id":4,"method":"skills/get","params":{"uri":"skill://nonexistent/SKILL.md"}}`)
	if bad["error"] == nil {
		t.Errorf("expected JSON-RPC error for unknown skill URI, got %+v", bad)
	}

	// 5. resources/directory/read lists SKILL.md and references/ inside skill directory.
	dirResp := postRPC(`{"jsonrpc":"2.0","id":5,"method":"resources/directory/read","params":{"uri":"skill://riptide-gherkin-bdd"}}`)
	dirRes, _ := dirResp["result"].(map[string]any)
	dirItems, _ := dirRes["resources"].([]any)
	if len(dirItems) < 2 {
		t.Fatalf("resources/directory/read returned %d items, want >= 2 (SKILL.md + references/): %+v", len(dirItems), dirResp)
	}
	foundSkillMD := false
	foundRefsDir := false
	for _, rawItem := range dirItems {
		item, _ := rawItem.(map[string]any)
		switch item["uri"] {
		case "skill://riptide-gherkin-bdd/SKILL.md":
			foundSkillMD = true
		case "skill://riptide-gherkin-bdd/references":
			foundRefsDir = true
		}
	}
	if !foundSkillMD || !foundRefsDir {
		t.Errorf("resources/directory/read missing expected entries (skillMD=%v, refsDir=%v): %+v", foundSkillMD, foundRefsDir, dirItems)
	}

	// 6. resources/directory/read inside references/ lists invariants.md.
	refsResp := postRPC(`{"jsonrpc":"2.0","id":6,"method":"resources/directory/read","params":{"uri":"skill://riptide-gherkin-bdd/references"}}`)
	refsRes, _ := refsResp["result"].(map[string]any)
	refsItems, _ := refsRes["resources"].([]any)
	if len(refsItems) != 1 {
		t.Fatalf("resources/directory/read(references) returned %d items, want 1: %+v", len(refsItems), refsResp)
	}
	refItem, _ := refsItems[0].(map[string]any)
	if refItem["uri"] != "skill://riptide-gherkin-bdd/references/invariants.md" {
		t.Errorf("references child uri = %v, want skill://riptide-gherkin-bdd/references/invariants.md", refItem["uri"])
	}
}

func TestSEP2640_StdioSubprocessConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary stdio SEP-2640 test in -short mode")
	}

	binPath := buildRiptideTestBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "mcp", "--sessions-dir", t.TempDir())
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	rpc := func(line string) map[string]any {
		t.Helper()
		if _, err := io.WriteString(stdinPipe, line+"\n"); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
		if !scanner.Scan() {
			t.Fatalf("unexpected EOF reading stdout (err=%v)\nstderr:\n%s", scanner.Err(), stderr.String())
		}
		var out map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON-RPC stdout line %q: %v", scanner.Text(), err)
		}
		return out
	}

	// 1. initialize advertises io.modelcontextprotocol/skills with directoryRead=true.
	initResp := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"skills-e2e","version":"1.0.0"}}}`)
	initResult, _ := initResp["result"].(map[string]any)
	caps, _ := initResult["capabilities"].(map[string]any)
	exts, _ := caps["extensions"].(map[string]any)
	skillsExt, ok := exts[skills.ExtensionID].(map[string]any)
	if !ok || skillsExt["directoryRead"] != true {
		t.Fatalf("expected capability extension %q with directoryRead=true, got %+v", skills.ExtensionID, caps)
	}

	_, _ = io.WriteString(stdinPipe, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	// 2. skills/list returns all 4 embedded skills over real stdio.
	listResp := rpc(`{"jsonrpc":"2.0","id":2,"method":"skills/list","params":{}}`)
	listResult, _ := listResp["result"].(map[string]any)
	listed, _ := listResult["skills"].([]any)
	if len(listed) != 4 {
		t.Fatalf("stdio skills/list returned %d skills, want 4: %+v", len(listed), listResp)
	}

	// 3. skills/get + resources/read over real stdio.
	getResp := rpc(`{"jsonrpc":"2.0","id":3,"method":"skills/get","params":{"uri":"skill://riptide-desktop-automation/SKILL.md"}}`)
	if getResp["error"] != nil {
		t.Fatalf("stdio skills/get returned error: %+v", getResp["error"])
	}
	readResp := rpc(`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"skill://riptide-desktop-automation/SKILL.md"}}`)
	readResult, _ := readResp["result"].(map[string]any)
	contents, _ := readResult["contents"].([]any)
	if len(contents) != 1 {
		t.Fatalf("stdio resources/read returned %d contents, want 1", len(contents))
	}
	firstContent, _ := contents[0].(map[string]any)
	if text, _ := firstContent["text"].(string); !strings.Contains(text, "riptide-macos-driver") {
		t.Errorf("unexpected skill text over stdio: %q", text)
	}

	// 4. Unknown skill URI returns JSON-RPC error over stdio.
	errResp := rpc(`{"jsonrpc":"2.0","id":5,"method":"skills/get","params":{"uri":"skill://missing/SKILL.md"}}`)
	if errResp["error"] == nil {
		t.Errorf("expected error for missing skill over stdio, got %+v", errResp)
	}

	_ = stdinPipe.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("riptide mcp exited with error: %v\nstderr:\n%s", err, stderr.String())
	}
}

func TestEmbeddedSkills_MatchAgentPluginBundle(t *testing.T) {
	pluginSkillsDir := filepath.Join("..", "..", "plugins", "riptide", "skills")
	entries, err := os.ReadDir(pluginSkillsDir)
	if err != nil {
		t.Fatalf("ReadDir(%q) failed: %v", pluginSkillsDir, err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 plugin skills in %q, got %d", pluginSkillsDir, len(entries))
	}

	seen := make(map[string]bool)
	err = filepath.WalkDir(pluginSkillsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(pluginSkillsDir, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		seen[relSlash] = true

		pluginBytes, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		embeddedBytes, err := fs.ReadFile(EmbeddedSkillsFS(), "skills/"+relSlash)
		if err != nil {
			t.Errorf("embedded skill file missing for plugin file %q: %v", relSlash, err)
			return nil
		}
		if !bytes.Equal(pluginBytes, embeddedBytes) {
			t.Errorf("skill file %q drifted between plugins/riptide/skills and pkg/mcpserver/skills", relSlash)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%q) failed: %v", pluginSkillsDir, err)
	}

	// Also verify no embedded skill files exist without a matching plugin bundle file.
	err = fs.WalkDir(EmbeddedSkillsFS(), "skills", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel := strings.TrimPrefix(path, "skills/")
		if !seen[rel] {
			t.Errorf("embedded skill file %q is missing from plugins/riptide/skills", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("fs.WalkDir(EmbeddedSkillsFS) failed: %v", err)
	}
}
