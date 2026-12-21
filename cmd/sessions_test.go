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

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSessionAndPeek_LargeRawLineOver64KB(t *testing.T) {
	base := t.TempDir()
	id := "session-large-raw"
	dir := filepath.Join(base, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	hugePayload := strings.Repeat("x", 320*1024)
	logContent := "2026/12/20 21:11:28 [log] Prompt: Large matrix run <nil>\n" +
		"2026/12/20 21:11:29 [status] Turn 1/32: Sending request... <nil>\n" +
		"2026/12/20 21:11:30 [raw] History Request " + hugePayload + "\n" +
		"2026/12/20 21:11:31 [action] Tool Call: click <nil>\n" +
		"2026/12/20 21:13:29 [status] Goal Achieved. <nil>\n" +
		"2026/12/20 21:13:30 [status] Session Finished. <nil>\n"
	logPath := filepath.Join(dir, "session.log")
	if err := os.WriteFile(logPath, []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := parseSession(id, logPath)
	if err != nil {
		t.Fatalf("parseSession failed on >64KB raw line: %v", err)
	}
	if rec.Prompt != "Large matrix run" {
		t.Errorf("Prompt = %q; want Large matrix run", rec.Prompt)
	}
	if rec.Status != "finished" {
		t.Errorf("Status = %q; want finished", rec.Status)
	}
	if len(rec.Turns) != 1 || rec.Turns[0].Action != "click" {
		t.Errorf("Turns = %+v; want 1 turn with action=click", rec.Turns)
	}

	prompt, status := peekSessionMetadata(logPath)
	if prompt != "Large matrix run" || status != "finished" {
		t.Errorf("peekSessionMetadata = (%q, %q); want (Large matrix run, finished)", prompt, status)
	}
}

func TestParseSession_ActiveStatusNotFalsePositive(t *testing.T) {
	base := t.TempDir()
	id := "session-active"
	dir := filepath.Join(base, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	logContent := "2026/12/20 21:11:28 [log] Prompt: Still running <nil>\n" +
		"2026/12/20 21:11:29 [status] Turn 1/10: Sending request... <nil>\n"
	logPath := filepath.Join(dir, "session.log")
	if err := os.WriteFile(logPath, []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := parseSession(id, logPath)
	if err != nil {
		t.Fatalf("parseSession failed: %v", err)
	}
	if rec.Status != "active" {
		t.Errorf("Status = %q; want active for in-progress session", rec.Status)
	}
}
