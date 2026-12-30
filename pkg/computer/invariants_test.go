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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

func TestInvariantMonitor_DefaultConfig(t *testing.T) {
	cfg := DefaultInvariantConfig()
	if !cfg.NoUncaughtExceptions || !cfg.NoConsoleErrors || !cfg.NoSecretLeaks {
		t.Fatalf("DefaultInvariantConfig() = %+v, want all built-in toggles true", cfg)
	}
}

func TestInvariantMonitor_PureGoEventsAndReport(t *testing.T) {
	m := NewInvariantMonitor(DefaultInvariantConfig(), nil)

	// Non-error console calls must not trigger NoConsoleErrors.
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeLog,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(`"benign log"`)}},
	})
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeWarning,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(`"benign warning"`)}},
	})

	if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
		t.Fatalf("turn 1 unexpected violations: %+v", v)
	}

	// Emit an uncaught exception and a console.error on turn 2.
	m.HandleEvent(&runtime.EventExceptionThrown{
		ExceptionDetails: &runtime.ExceptionDetails{
			Text:       "Uncaught",
			URL:        "https://example.test/app.js",
			LineNumber: 41,
			Exception: &runtime.RemoteObject{
				Type:        runtime.RemoteObjectTypeObject,
				Subtype:     runtime.RemoteObjectSubtypeError,
				Description: "TypeError: Cannot read properties of null (reading 'click')",
			},
		},
	})
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeError,
		Args: []*runtime.RemoteObject{
			{Type: runtime.RemoteObjectTypeString, Value: []byte(`"API failed"`)},
			{Type: runtime.RemoteObjectTypeNumber, Value: []byte(`500`)},
		},
	})

	v2 := m.CheckTurn(context.Background(), 2)
	if len(v2) != 2 {
		t.Fatalf("turn 2 violations = %d (%+v), want 2", len(v2), v2)
	}
	if v2[0].Kind != InvariantUncaughtException || v2[0].Turn != 2 || v2[0].URL != "https://example.test/app.js" {
		t.Errorf("unexpected exception violation: %+v", v2[0])
	}
	if !strings.Contains(v2[0].Message, "TypeError: Cannot read properties of null") {
		t.Errorf("exception message missing error description: %q", v2[0].Message)
	}
	if v2[1].Kind != InvariantConsoleError || v2[1].Turn != 2 || !strings.Contains(v2[1].Message, "API failed 500") {
		t.Errorf("unexpected console error violation: %+v", v2[1])
	}

	// Turn 3 has no new events.
	if v3 := m.CheckTurn(context.Background(), 3); len(v3) != 0 {
		t.Fatalf("turn 3 unexpected violations: %+v", v3)
	}

	// Late-arriving event after final CheckTurn is flushed by Finalize.
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeError,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(`"late error"`)}},
	})

	rep1 := m.Finalize()
	if rep1.Passed {
		t.Fatalf("Finalize().Passed = true, want false")
	}
	if len(rep1.Violations) != 3 {
		t.Fatalf("Finalize().Violations len = %d, want 3: %+v", len(rep1.Violations), rep1.Violations)
	}
	if rep1.ChecksRun == 0 {
		t.Errorf("Finalize().ChecksRun = 0, want > 0")
	}

	// Finalize must be idempotent.
	rep2 := m.Finalize()
	if len(rep2.Violations) != len(rep1.Violations) || rep2.Passed != rep1.Passed {
		t.Fatalf("Finalize() not idempotent: first=%+v second=%+v", rep1, rep2)
	}
}

func TestInvariantMonitor_TogglesDisabled(t *testing.T) {
	cfg := InvariantConfig{
		NoUncaughtExceptions: false,
		NoConsoleErrors:      false,
		NoSecretLeaks:        false,
	}
	m := NewInvariantMonitor(cfg, nil)

	m.HandleEvent(&runtime.EventExceptionThrown{
		ExceptionDetails: &runtime.ExceptionDetails{Text: "Uncaught boom"},
	})
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeError,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(`"err"`)}},
	})

	if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
		t.Fatalf("expected no violations when toggles disabled, got %+v", v)
	}
	if rep := m.Finalize(); !rep.Passed {
		t.Fatalf("expected Passed=true when toggles disabled, got %+v", rep)
	}
}

func TestInvariantMonitor_SecretLeakDetectionNeverStoresRawSecrets(t *testing.T) {
	rawAPIKey := "AIzaSy-SUPER-SECRET-TOKEN+999/xyz"
	encodedAPIKey := url.QueryEscape(rawAPIKey)

	store, err := NewSecretStore(map[string]string{
		"GEMINI_API_KEY": rawAPIKey,
	})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	domContent := "Welcome to studio! Debug header: " + rawAPIKey + " end."
	m := NewInvariantMonitor(DefaultInvariantConfig(), store)
	m.domSampler = func(ctx context.Context) (string, error) {
		return domContent, nil
	}

	// 1. Leak via non-error console.log (must still trigger NoSecretLeaks).
	m.HandleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeLog,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(fmt.Sprintf("%q", "using key="+rawAPIKey))}},
	})
	// 2. Leak via URL-encoded secret inside an uncaught exception.
	m.HandleEvent(&runtime.EventExceptionThrown{
		ExceptionDetails: &runtime.ExceptionDetails{
			Text: "Fetch failed for https://api.example.test?key=" + encodedAPIKey,
			URL:  "https://api.example.test/client.js?key=" + encodedAPIKey,
		},
	})

	v := m.CheckTurn(context.Background(), 1)
	if len(v) < 3 {
		t.Fatalf("expected >= 3 violations (exception + console leak + exception leak + dom leak), got %d: %+v", len(v), v)
	}

	secretLeakCount := 0
	for _, viol := range v {
		if viol.Kind == InvariantSecretLeak {
			secretLeakCount++
			if !strings.Contains(viol.Message, "GEMINI_API_KEY") {
				t.Errorf("secret leak violation should identify secret name, got: %q", viol.Message)
			}
		}
	}
	if secretLeakCount != 3 {
		t.Errorf("secret leak violations = %d, want 3 (console + exception + dom): %+v", secretLeakCount, v)
	}

	// Verify ZERO raw or URL-encoded secret material anywhere in the serialized report.
	rep := m.Finalize()
	payload, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal(report): %v", err)
	}
	jsonStr := string(payload)
	if strings.Contains(jsonStr, rawAPIKey) {
		t.Fatalf("RAW SECRET LEAKED INTO InvariantReport JSON: %s", jsonStr)
	}
	if strings.Contains(jsonStr, encodedAPIKey) {
		t.Fatalf("ENCODED SECRET LEAKED INTO InvariantReport JSON: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, "[REDACTED:GEMINI_API_KEY]") {
		t.Errorf("expected redacted placeholder in report JSON, got: %s", jsonStr)
	}
}

func TestInvariantMonitor_TemporalPredicates(t *testing.T) {
	t.Run("always_passes_and_fails_on_false_or_error", func(t *testing.T) {
		cfg := InvariantConfig{
			Predicates: []TemporalPredicate{
				{Name: "non_negative_assets", Kind: PredicateAlways, JSExpr: "window.assetCount >= 0"},
			},
		}
		m := NewInvariantMonitor(cfg, nil)

		results := []struct {
			ok  bool
			err error
		}{
			{ok: true},
			{ok: false},
			{err: errors.New("ReferenceError: window is undefined")},
		}
		idx := 0
		m.jsEvaluator = func(ctx context.Context, expr string) (bool, error) {
			r := results[idx]
			idx++
			return r.ok, r.err
		}

		if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
			t.Fatalf("turn 1 unexpected violation: %+v", v)
		}
		v2 := m.CheckTurn(context.Background(), 2)
		if len(v2) != 1 || v2[0].Kind != InvariantPredicateAlways || v2[0].Name != "non_negative_assets" || v2[0].Turn != 2 {
			t.Fatalf("turn 2 violation mismatch: %+v", v2)
		}
		v3 := m.CheckTurn(context.Background(), 3)
		if len(v3) != 1 || v3[0].Kind != InvariantPredicateAlways || !strings.Contains(v3[0].Message, "ReferenceError") {
			t.Fatalf("turn 3 violation mismatch: %+v", v3)
		}
		rep := m.Finalize()
		if rep.Passed || len(rep.Violations) != 2 {
			t.Fatalf("Finalize() = %+v, want Passed=false with 2 violations", rep)
		}
	})

	t.Run("eventually_satisfied_within_turns_and_tolerates_early_error", func(t *testing.T) {
		cfg := InvariantConfig{
			Predicates: []TemporalPredicate{
				{Name: "board_ready", Kind: PredicateEventually, JSExpr: "window.ready === true", WithinTurns: 3},
			},
		}
		m := NewInvariantMonitor(cfg, nil)

		calls := 0
		m.jsEvaluator = func(ctx context.Context, expr string) (bool, error) {
			calls++
			switch calls {
			case 1:
				return false, errors.New("transient init error")
			case 2:
				return true, nil
			default:
				t.Errorf("eventually predicate re-evaluated after already satisfied (call %d)", calls)
				return false, nil
			}
		}

		if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
			t.Fatalf("turn 1 should not expire yet: %+v", v)
		}
		if v := m.CheckTurn(context.Background(), 2); len(v) != 0 {
			t.Fatalf("turn 2 satisfied should have no violations: %+v", v)
		}
		// Turn 3 must not re-evaluate once satisfied.
		if v := m.CheckTurn(context.Background(), 3); len(v) != 0 {
			t.Fatalf("turn 3 should have no violations: %+v", v)
		}
		if rep := m.Finalize(); !rep.Passed {
			t.Fatalf("Finalize() = %+v, want Passed=true", rep)
		}
	})

	t.Run("eventually_expires_at_within_turns_without_duplicates", func(t *testing.T) {
		cfg := InvariantConfig{
			Predicates: []TemporalPredicate{
				{Name: "spinner_gone", Kind: PredicateEventually, JSExpr: "!window.busy", WithinTurns: 2},
			},
		}
		m := NewInvariantMonitor(cfg, nil)
		m.jsEvaluator = func(ctx context.Context, expr string) (bool, error) {
			return false, nil
		}

		if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
			t.Fatalf("turn 1 should not expire yet: %+v", v)
		}
		v2 := m.CheckTurn(context.Background(), 2)
		if len(v2) != 1 || v2[0].Kind != InvariantPredicateEventually || v2[0].Turn != 2 {
			t.Fatalf("turn 2 expected expiry violation, got %+v", v2)
		}
		// Turn 3 and Finalize must not emit duplicate expiry violations.
		if v3 := m.CheckTurn(context.Background(), 3); len(v3) != 0 {
			t.Fatalf("turn 3 should not duplicate expiry violation: %+v", v3)
		}
		rep := m.Finalize()
		if rep.Passed || len(rep.Violations) != 1 {
			t.Fatalf("Finalize() = %+v, want exactly 1 expiry violation", rep)
		}
	})

	t.Run("eventually_unresolved_caught_in_finalize", func(t *testing.T) {
		cfg := InvariantConfig{
			Predicates: []TemporalPredicate{
				{Name: "unbounded_done", Kind: PredicateEventually, JSExpr: "window.done === true", WithinTurns: 0},
				{Name: "early_stop_done", Kind: PredicateEventually, JSExpr: "window.otherDone === true", WithinTurns: 10},
			},
		}
		m := NewInvariantMonitor(cfg, nil)
		m.jsEvaluator = func(ctx context.Context, expr string) (bool, error) {
			return false, nil
		}

		if v := m.CheckTurn(context.Background(), 1); len(v) != 0 {
			t.Fatalf("turn 1 unexpected violation: %+v", v)
		}
		rep := m.Finalize()
		if rep.Passed {
			t.Fatalf("Finalize().Passed = true, want false for unresolved eventually predicates")
		}
		if len(rep.Violations) != 2 {
			t.Fatalf("Finalize().Violations len = %d, want 2: %+v", len(rep.Violations), rep.Violations)
		}
	})
}

func TestInvariantMonitor_ConcurrentEventsRace(t *testing.T) {
	store, err := NewSecretStore(map[string]string{"TOKEN": "secret-race-value-123"})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	m := NewInvariantMonitor(DefaultInvariantConfig(), store)
	m.domSampler = func(ctx context.Context) (string, error) {
		return "safe dom text", nil
	}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				m.HandleEvent(&runtime.EventConsoleAPICalled{
					Type: runtime.ConsoleAPICalledTypeError,
					Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(fmt.Sprintf(`"err-%d-%d"`, id, i))}},
				})
				m.HandleEvent(&runtime.EventExceptionThrown{
					ExceptionDetails: &runtime.ExceptionDetails{Text: fmt.Sprintf("exc-%d-%d", id, i)},
				})
			}
		}(g)
	}
	for turn := 1; turn <= 10; turn++ {
		_ = m.CheckTurn(context.Background(), turn)
	}
	wg.Wait()

	rep := m.Finalize()
	if rep.Passed {
		t.Fatalf("expected violations from concurrent error/exception injection")
	}
	if len(rep.Violations) != 200 {
		t.Fatalf("expected 200 total violations (100 errors + 100 exceptions), got %d", len(rep.Violations))
	}
}

// TestInvariantMonitor_ChromeCDPIntegration launches headless Chrome against an
// offline httptest server and verifies Layer 1 catches a real uncaught JS
// exception, a real console.error, a DOM secret leak (without storing raw
// secret values), and live always/eventually JS predicates over CDP.
func TestInvariantMonitor_ChromeCDPIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Chrome CDP integration test in -short mode")
	}

	const testSecret = "sk-test-cdp-invariant-987654321"

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html>
<body>
  <div id="status">loading</div>
  <div id="leak"></div>
  <script>
    window.__count = 1;
    window.__ready = false;
    window.triggerErrors = function() {
      console.error("synthetic console error from fixture");
      setTimeout(function() {
        throw new Error("synthetic uncaught exception from fixture");
      }, 10);
    };
    window.leakSecretToDOM = function(val) {
      document.getElementById("leak").innerText = "Leaked: " + val;
    };
    window.markReady = function() {
      window.__ready = true;
      document.getElementById("status").innerText = "ready";
    };
  </script>
</body>
</html>`)
	}))
	defer ts.Close()

	testCtx, testCancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer testCancel()

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WindowSize(1024, 768),
		chromedp.NoSandbox,
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(testCtx, opts...)
	defer allocCancel()

	store, err := NewSecretStore(map[string]string{"API_KEY": testSecret})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}

	cfg := DefaultInvariantConfig()
	cfg.Predicates = []TemporalPredicate{
		{Name: "count_positive", Kind: PredicateAlways, JSExpr: "window.__count > 0"},
		{Name: "page_ready", Kind: PredicateEventually, JSExpr: "window.__ready === true", WithinTurns: 3},
	}
	mon := NewInvariantMonitor(cfg, store)

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if err := mon.Attach(ctx); err != nil {
		t.Fatalf("mon.Attach: %v", err)
	}

	if err := chromedp.Do(ctx,
		chromedp.Navigate(ts.URL),
		chromedp.WaitReady(chromedp.CSS("#status")),
	); err != nil {
		t.Fatalf("chromedp.Navigate(%q): %v", ts.URL, err)
	}

	// Turn 1: clean page (always passes, eventually not yet true).
	if v1 := mon.CheckTurn(ctx, 1); len(v1) != 0 {
		t.Fatalf("turn 1 expected no violations, got %+v", v1)
	}

	// Turn 2: trigger real console.error, uncaught exception, DOM secret leak, and satisfy eventually predicate.
	evalCtx, evalCancel := context.WithTimeout(ctx, 5*time.Second)
	_, err = chromedp.Run(evalCtx, chromedp.Evaluate[any](fmt.Sprintf(`(() => {
		window.triggerErrors();
		window.leakSecretToDOM(%q);
		window.markReady();
	})()`, testSecret)))
	evalCancel()
	if err != nil {
		t.Fatalf("trigger fixture script: %v", err)
	}

	// Wait briefly for the 10ms setTimeout uncaught exception to fire over CDP.
	time.Sleep(150 * time.Millisecond)

	v2 := mon.CheckTurn(ctx, 2)
	var sawException, sawConsoleErr, sawDOMLeak bool
	for _, viol := range v2 {
		switch viol.Kind {
		case InvariantUncaughtException:
			if strings.Contains(viol.Message, "synthetic uncaught exception from fixture") {
				sawException = true
			}
		case InvariantConsoleError:
			if strings.Contains(viol.Message, "synthetic console error from fixture") {
				sawConsoleErr = true
			}
		case InvariantSecretLeak:
			if viol.Source == "dom" && strings.Contains(viol.Message, "API_KEY") {
				sawDOMLeak = true
			}
		}
	}
	if !sawException {
		t.Errorf("expected real CDP uncaught exception violation, got: %+v", v2)
	}
	if !sawConsoleErr {
		t.Errorf("expected real CDP console.error violation, got: %+v", v2)
	}
	if !sawDOMLeak {
		t.Errorf("expected DOM secret leak violation, got: %+v", v2)
	}

	rep := mon.Finalize()
	if rep.Passed {
		t.Fatalf("Finalize().Passed = true, want false")
	}

	// Confirm the raw secret never leaked into the report JSON.
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal(rep): %v", err)
	}
	if strings.Contains(string(rawJSON), testSecret) {
		t.Fatalf("RAW SECRET APPEARED IN FINAL REPORT: %s", string(rawJSON))
	}

	// Confirm no temporal predicate violations occurred (count_positive held and page_ready resolved on turn 2).
	for _, viol := range rep.Violations {
		if viol.Kind == InvariantPredicateAlways || viol.Kind == InvariantPredicateEventually {
			t.Errorf("unexpected temporal predicate violation: %+v", viol)
		}
	}
}
