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
	"strings"
	"testing"
)

func TestBuildSystemInstructionWithOptions_BDDMode(t *testing.T) {
	defaultSI := buildSystemInstructionWithOptions(nil, "default")
	defaultText := defaultSI.Parts[0].Text
	if strings.Contains(defaultText, "The Gherkin Translation Matrix") {
		t.Error("default mode should not inject BDD skill prompt")
	}

	store, err := NewSecretStore(map[string]string{"GEMINI_API_KEY": "secret-val-123"})
	if err != nil {
		t.Fatalf("NewSecretStore failed: %v", err)
	}

	bddSI := buildSystemInstructionWithOptions(store, "bdd")
	bddText := bddSI.Parts[0].Text
	for _, want := range []string{
		"SAFETY RULES:",
		"The Gherkin Translation Matrix",
		"Expected Outcomes (Then)",
		"{{secret:GEMINI_API_KEY}}",
	} {
		if !strings.Contains(bddText, want) {
			t.Errorf("bdd system instruction missing %q", want)
		}
	}

	upperSI := buildSystemInstructionWithOptions(nil, "BDD")
	if !strings.Contains(upperSI.Parts[0].Text, "The Gherkin Translation Matrix") {
		t.Error("case-insensitive BDD mode should inject BDD skill prompt")
	}
}
