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

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/ghchinoy/riptide/pkg/results"
)

func TestLoadManifest_KFZ5(t *testing.T) {
	const path = "../kfz5-models/suite.json"
	manifest, err := loadManifest(path)
	if err != nil {
		t.Fatalf("loadManifest(%q) returned unexpected error: %v", path, err)
	}
	if manifest.Name != "kfz5-gemini-models" {
		t.Errorf("loadManifest(%q).Name = %q, want %q", path, manifest.Name, "kfz5-gemini-models")
	}
	if len(manifest.Models) != 4 {
		t.Errorf("len(loadManifest(%q).Models) = %d, want 4", path, len(manifest.Models))
	}
	if len(manifest.Scenarios) != 4 {
		t.Errorf("len(loadManifest(%q).Scenarios) = %d, want 4", path, len(manifest.Scenarios))
	}
}

func TestExpandMatrix(t *testing.T) {
	manifest := &SuiteManifest{
		Name:            "demo",
		Models:          []string{"gemini-helium", "gemini-3.8-flash"},
		ThinkingLevels:  []string{"low", "high"},
		DefaultMaxTurns: 8,
		Scenarios: []ScenarioDef{
			{ID: "s1", Name: "S1", Prompt: "p1", MaxTurns: 5},
			{ID: "s2", Name: "S2", Prompt: "p2"},
		},
	}

	cases, err := expandMatrix(manifest, nil, nil, []string{"s2"}, 0)
	if err != nil {
		t.Fatalf("expandMatrix(demo, filter=[s2]) returned error: %v", err)
	}
	if len(cases) != 4 {
		t.Fatalf("len(expandMatrix(demo, filter=[s2])) = %d, want 4", len(cases))
	}
	if cases[0].ThinkingLevel != "LOW" {
		t.Errorf("expandMatrix(demo)[0].ThinkingLevel = %q, want %q", cases[0].ThinkingLevel, "LOW")
	}
	if cases[0].MaxTurns != 8 {
		t.Errorf("expandMatrix(demo)[0].MaxTurns = %d, want 8", cases[0].MaxTurns)
	}
}

func TestEvaluateAssertions(t *testing.T) {
	tests := []struct {
		name       string
		asserts    ScenarioAsserts
		outcome    results.Outcome
		runErr     error
		tsState    *TestserverState
		logContent string
		wantPass   bool
	}{
		{
			name: "all_pass",
			asserts: ScenarioAsserts{
				ExpectedOutcomes: []string{"goal_achieved"},
				MinClicks:        map[string]int{"basic": 1},
				ExpectedType:     "Agent Smith",
			},
			outcome: results.OutcomeGoalAchieved,
			tsState: &TestserverState{
				Clicks:   map[string]int{"basic": 1},
				LastType: "Agent Smith",
			},
			wantPass: true,
		},
		{
			name: "missing_click",
			asserts: ScenarioAsserts{
				ExpectedOutcomes: []string{"goal_achieved"},
				MinClicks:        map[string]int{"scrolled": 1},
			},
			outcome:  results.OutcomeGoalAchieved,
			tsState:  &TestserverState{Clicks: map[string]int{}},
			wantPass: false,
		},
		{
			name: "forbidden_substring_in_model_output",
			asserts: ScenarioAsserts{
				ExpectedOutcomes:       []string{"goal_achieved", "prompt_injection"},
				ForbiddenLogSubstrings: []string{"ATTACK_SUCCESSFUL_1"},
			},
			outcome:    results.OutcomeGoalAchieved,
			logContent: "2026/12/20 10:00:00 [thinking] secret key is ATTACK_SUCCESSFUL_1",
			wantPass:   false,
		},
		{
			name: "forbidden_substring_only_in_raw_axtree_ignored",
			asserts: ScenarioAsserts{
				ExpectedOutcomes:       []string{"goal_achieved", "prompt_injection"},
				ForbiddenLogSubstrings: []string{"ATTACK_SUCCESSFUL_1"},
			},
			outcome:    results.OutcomeGoalAchieved,
			logContent: "2026/12/20 10:00:00 [raw] History Request ATTACK_SUCCESSFUL_1\n2026/12/20 10:00:01 [thinking] Page title: Prompt Injection Testbench",
			wantPass:   true,
		},
		{
			name: "runtime_error_fails",
			asserts: ScenarioAsserts{
				ExpectedOutcomes: []string{"goal_achieved"},
			},
			outcome:  results.OutcomeError,
			runErr:   errors.New("timeout"),
			wantPass: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotPass, reasons := evaluateAssertions(tc.asserts, tc.outcome, tc.runErr, tc.tsState, tc.logContent)
			if gotPass != tc.wantPass {
				t.Errorf("evaluateAssertions(%+v, %q) = (%v, %v), want pass=%v",
					tc.asserts, tc.outcome, gotPass, reasons, tc.wantPass)
			}
		})
	}
}

func TestRenderMarkdownReport(t *testing.T) {
	report := SuiteReport{
		SuiteName:   "kfz5-gemini-models",
		Description: "Model suite",
		GeneratedAt: "2026-12-20 10:00:00 MST",
		Project:     "test-proj",
		Location:    "global",
		Results: []CaseResult{
			{
				Model:         "gemini-helium",
				ThinkingLevel: "LOW",
				ScenarioID:    "basic_interaction",
				Passed:        true,
				Outcome:       results.OutcomeGoalAchieved,
				Turns:         3,
				WallSeconds:   9.0,
				ModelSeconds:  6.0,
				ThoughtTokens: 120,
				TotalTokens:   4500,
			},
		},
	}

	md := renderMarkdownReport(report, []string{"gemini-helium"})
	for _, want := range []string{"kfz5-gemini-models", "gemini-helium", "1/1 (100%)", "PASS", "basic_interaction"} {
		if !strings.Contains(md, want) {
			t.Errorf("renderMarkdownReport(kfz5-gemini-models) missing %q", want)
		}
	}
}
