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
	"embed"
	"io/fs"

	"github.com/ghchinoy/mcpkit/skills"
)

// embeddedSkillsFS holds Riptide's canonical Agent Skills served over SEP-2640
// (io.modelcontextprotocol/skills) with zero external filesystem dependencies.
//
//go:embed all:skills
var embeddedSkillsFS embed.FS

func defaultSkillsOptions() *skills.Options {
	return &skills.Options{
		Root:          "skills",
		DirectoryRead: true,
	}
}

// EmbeddedSkillsFS returns the read-only fs.FS containing Riptide's embedded
// Agent Skills.
func EmbeddedSkillsFS() fs.FS {
	return embeddedSkillsFS
}
