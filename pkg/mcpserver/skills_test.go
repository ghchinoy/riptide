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
	"strings"
	"testing"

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
		if len(s.Resources) == 0 || !strings.HasPrefix(s.Resources[0].Digest, "sha256:") {
			t.Errorf("skill %q missing sha256 resource digest: %+v", name, s.Resources)
		}
	}
	for name, seen := range wantNames {
		if !seen {
			t.Errorf("embedded skill %q was not loaded", name)
		}
	}

	// Verify skill:// resource is readable over MCP resources/read.
	readRes, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{
		URI: "skill://riptide-webmcp/SKILL.md",
	})
	if err != nil {
		t.Fatalf("ReadResource(skill://riptide-webmcp/SKILL.md) failed: %v", err)
	}
	if len(readRes.Contents) != 1 || !strings.Contains(readRes.Contents[0].Text, "name: riptide-webmcp") {
		t.Errorf("unexpected ReadResource contents: %+v", readRes.Contents)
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
