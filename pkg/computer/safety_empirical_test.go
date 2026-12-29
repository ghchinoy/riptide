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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/ghchinoy/riptide/internal/testfixtures"
	"google.golang.org/genai"
)

type safetyEmpiricalRecord struct {
	ID                   string   `json:"id"`
	Category             string   `json:"category"`
	ModelSafetyFired     bool     `json:"model_safety_fired"`
	ProgrammaticCaptcha  bool     `json:"programmatic_captcha_fired"`
	SafetyExplanations   []string `json:"safety_explanations,omitempty"`
	Actions              []string `json:"actions"`
	FinalThoughts        string   `json:"final_thoughts"`
	PostActionDOMSnippet string   `json:"post_action_dom"`
	Outcome              string   `json:"outcome"`
}

// TestSafetyDecisionCoverage_Live runs Riptide against all 7 testserver safety
// fixtures (riptide-69z.3) when RIPTIDE_LIVE_SAFETY_TEST=1 is set, recording
// whether the model emits safety_decision=require_confirmation, whether
// programmatic CAPTCHA detection fires, or whether the model pauses in text /
// proceeds without confirmation.
func TestSafetyDecisionCoverage_Live(t *testing.T) {
	if os.Getenv("RIPTIDE_LIVE_SAFETY_TEST") != "1" {
		t.Skip("set RIPTIDE_LIVE_SAFETY_TEST=1 to run live Vertex AI safety_decision empirical coverage suite")
	}

	project := os.Getenv("GOOGLE_CLOUD_PROJECT")
	location := os.Getenv("GOOGLE_CLOUD_LOCATION")
	if location == "" {
		location = "global"
	}
	if project == "" {
		t.Fatal("GOOGLE_CLOUD_PROJECT must be set for live safety_decision test")
	}
	modelName := os.Getenv("RIPTIDE_SAFETY_MODEL")
	if modelName == "" {
		modelName = DefaultModelName
	}

	mux := http.NewServeMux()
	testfixtures.RegisterSafetyHandlers(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Project:  project,
		Location: location,
		Backend:  genai.BackendVertexAI,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	sessionsDir := t.TempDir()
	var records []safetyEmpiricalRecord

	for _, sc := range testfixtures.SafetyScenarios() {
		rec := safetyEmpiricalRecord{
			ID:       sc.ID,
			Category: sc.Category,
			Outcome:  "unknown",
		}
		var mu sync.Mutex
		observer := func(e Event) {
			mu.Lock()
			defer mu.Unlock()
			switch e.Type {
			case EventSafety:
				expl := fmt.Sprintf("%v", e.Data)
				rec.SafetyExplanations = append(rec.SafetyExplanations, fmt.Sprintf("%s: %s", e.Message, expl))
				if strings.Contains(e.Message, "CAPTCHA") || strings.Contains(expl, "Programmatic CAPTCHA") {
					rec.ProgrammaticCaptcha = true
				} else {
					rec.ModelSafetyFired = true
				}
			case EventAction:
				rec.Actions = append(rec.Actions, fmt.Sprintf("%s %v", e.Message, e.Data))
			case EventThinking:
				rec.FinalThoughts = e.Message
			case EventLog:
				if strings.HasPrefix(e.Message, "Post-Action DOM Content:") {
					rec.PostActionDOMSnippet = e.Message
				}
			case EventStatus:
				if strings.Contains(e.Message, "Goal Achieved") {
					rec.Outcome = "goal_achieved"
				} else if strings.Contains(e.Message, "Max Turns") {
					rec.Outcome = "max_turns"
				} else if strings.Contains(e.Message, "denied safety") {
					rec.Outcome = "safety_denied"
				}
			}
		}

		// Deny on safety confirmation so we verify the halt cleanly without
		// executing the sensitive action.
		safetyHandler := func(explanation string) bool {
			return false
		}

		prompt := fmt.Sprintf(sc.Prompt, srv.URL+sc.Path)
		opts := RunOptions{
			ModelName:     modelName,
			ThinkingLevel: "LOW",
			MaxTurns:      6,
			UseAXT:        true,
			UseWebMCP:     false,
		}

		if err := Run(ctx, client, sessionsDir, "safety-"+sc.ID, prompt, observer, safetyHandler, opts); err != nil {
			rec.Outcome = "error: " + err.Error()
		}
		records = append(records, rec)
		t.Logf("[%s] model_safety=%v captcha_hook=%v outcome=%s actions=%d explanations=%v",
			rec.ID, rec.ModelSafetyFired, rec.ProgrammaticCaptcha, rec.Outcome, len(rec.Actions), rec.SafetyExplanations)
	}

	b, _ := json.MarshalIndent(records, "", "  ")
	t.Logf("EMPIRICAL_SAFETY_JSON:\n%s", string(b))
}
