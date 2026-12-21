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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

const (
	invariantEvalTimeout = 5 * time.Second
	maxDOMSampleBytes    = 65536
	maxViolationSnippet  = 240
)

// TemporalPredicateKind identifies the temporal modality of a declarative JS predicate.
type TemporalPredicateKind string

const (
	// PredicateAlways must evaluate to truthy on every checked turn.
	PredicateAlways TemporalPredicateKind = "always"
	// PredicateEventually must evaluate to truthy at least once within
	// WithinTurns (or before Finalize if WithinTurns <= 0).
	PredicateEventually TemporalPredicateKind = "eventually"
)

// TemporalPredicate defines an optional declarative Bombadil-style JS invariant
// evaluated on each turn against the live browser page.
type TemporalPredicate struct {
	Name        string                `json:"name"`
	Kind        TemporalPredicateKind `json:"kind"`
	JSExpr      string                `json:"js_expr"`
	WithinTurns int                   `json:"within_turns,omitempty"`
}

// InvariantConfig configures Layer 1 deterministic CDP invariants monitored
// continuously across every turn of a Riptide browser session.
type InvariantConfig struct {
	NoUncaughtExceptions bool                `json:"no_uncaught_exceptions"`
	NoConsoleErrors      bool                `json:"no_console_errors"`
	NoSecretLeaks        bool                `json:"no_secret_leaks"`
	Predicates           []TemporalPredicate `json:"predicates,omitempty"`
}

// DefaultInvariantConfig returns the recommended Layer 1 invariant defaults
// with uncaught exception, console error, and secret leak detection enabled.
func DefaultInvariantConfig() InvariantConfig {
	return InvariantConfig{
		NoUncaughtExceptions: true,
		NoConsoleErrors:      true,
		NoSecretLeaks:        true,
	}
}

// InvariantKind categorizes a detected Layer 1 invariant violation.
type InvariantKind string

const (
	InvariantUncaughtException InvariantKind = "uncaught_exception"
	InvariantConsoleError      InvariantKind = "console_error"
	InvariantSecretLeak        InvariantKind = "secret_leak"
	InvariantPredicateAlways   InvariantKind = "predicate_always"
	InvariantPredicateEventually InvariantKind = "predicate_eventually"
)

// InvariantViolation records a single deterministic invariant failure.
// All human-readable fields are redacted against SecretStore so raw secret
// values are never stored or logged.
type InvariantViolation struct {
	Kind    InvariantKind `json:"kind"`
	Name    string        `json:"name"`
	Turn    int           `json:"turn"`
	Message string        `json:"message"`
	Source  string        `json:"source,omitempty"`
	URL     string        `json:"url,omitempty"`
}

// InvariantReport summarizes all Layer 1 invariant checks over a session.
type InvariantReport struct {
	Passed     bool                 `json:"passed"`
	Violations []InvariantViolation `json:"violations,omitempty"`
	ChecksRun  int                  `json:"checks_run"`
}

type pendingException struct {
	message string
	url     string
}

type pendingConsoleError struct {
	message string
}

type pendingSecretLeak struct {
	source  string
	message string
	url     string
}

type predicateState struct {
	satisfied     bool
	satisfiedTurn int
	expired       bool
	evalCount     int
	lastErr       string
}

// InvariantMonitor attaches CDP Runtime listeners to a chromedp target and
// evaluates built-in and declarative JS invariants on every turn without LLM cost.
type InvariantMonitor struct {
	cfg     InvariantConfig
	secrets *SecretStore

	mu                  sync.Mutex
	pendingExceptions   []pendingException
	pendingConsoleErrs  []pendingConsoleError
	pendingSecretLeaks  []pendingSecretLeak
	predicateStates     []predicateState
	violations          []InvariantViolation
	checksRun           int
	lastTurn            int

	// Overridable in unit tests to exercise DOM sampling and JS predicates without Chrome.
	domSampler  func(ctx context.Context) (string, error)
	jsEvaluator func(ctx context.Context, expr string) (bool, error)
}

// NewInvariantMonitor constructs a Layer 1 InvariantMonitor with the given
// configuration and optional SecretStore for leak detection and redaction.
func NewInvariantMonitor(cfg InvariantConfig, secrets *SecretStore) *InvariantMonitor {
	preds := make([]TemporalPredicate, len(cfg.Predicates))
	copy(preds, cfg.Predicates)
	cfg.Predicates = preds

	return &InvariantMonitor{
		cfg:             cfg,
		secrets:         secrets,
		predicateStates: make([]predicateState, len(cfg.Predicates)),
		domSampler:      defaultSampleDOMText,
		jsEvaluator:     defaultEvalJSPredicate,
	}
}

// Attach registers the monitor's CDP Runtime event listener on ctx using
// chromedp.Listen. Callers creating a new tab can also pass
// chromedp.WithListener(m.HandleEvent) to capture startup events before the
// first command runs.
func (m *InvariantMonitor) Attach(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if err := chromedp.Listen(ctx, m.HandleEvent); err != nil {
		return fmt.Errorf("attach invariant monitor listener: %w", err)
	}
	return nil
}

// HandleEvent processes incoming CDP events from chromedp.Listen or
// chromedp.WithListener. It returns quickly without issuing CDP commands and
// never stores raw secret values.
func (m *InvariantMonitor) HandleEvent(ev any) {
	if m == nil || ev == nil {
		return
	}

	switch e := ev.(type) {
	case *runtime.EventExceptionThrown:
		if e == nil || e.ExceptionDetails == nil {
			return
		}
		rawMsg := formatExceptionDetails(e.ExceptionDetails)
		rawURL := e.ExceptionDetails.URL
		redactedMsg := truncateText(m.redact(rawMsg), maxViolationSnippet)
		redactedURL := m.redact(rawURL)

		var leaked []string
		if m.cfg.NoSecretLeaks {
			leaked = detectLeakedSecrets(m.secrets, rawMsg+" "+rawURL)
		}

		m.mu.Lock()
		if m.cfg.NoUncaughtExceptions {
			m.pendingExceptions = append(m.pendingExceptions, pendingException{
				message: redactedMsg,
				url:     redactedURL,
			})
		}
		if len(leaked) > 0 {
			m.pendingSecretLeaks = append(m.pendingSecretLeaks, pendingSecretLeak{
				source:  "cdp_runtime",
				message: fmt.Sprintf("secret(s) [%s] leaked in uncaught exception: %s", strings.Join(leaked, ", "), redactedMsg),
				url:     redactedURL,
			})
		}
		m.mu.Unlock()

	case *runtime.EventConsoleAPICalled:
		if e == nil {
			return
		}
		rawMsg := formatConsoleArgs(e.Args)
		redactedMsg := truncateText(m.redact(rawMsg), maxViolationSnippet)

		var leaked []string
		if m.cfg.NoSecretLeaks {
			leaked = detectLeakedSecrets(m.secrets, rawMsg)
		}

		isError := e.Type == runtime.ConsoleAPICalledTypeError

		m.mu.Lock()
		if m.cfg.NoConsoleErrors && isError {
			m.pendingConsoleErrs = append(m.pendingConsoleErrs, pendingConsoleError{
				message: redactedMsg,
			})
		}
		if len(leaked) > 0 {
			m.pendingSecretLeaks = append(m.pendingSecretLeaks, pendingSecretLeak{
				source:  "console",
				message: fmt.Sprintf("secret(s) [%s] leaked in console.%s output: %s", strings.Join(leaked, ", "), e.Type, redactedMsg),
			})
		}
		m.mu.Unlock()
	}
}

// CheckTurn drains CDP runtime events accumulated since the previous check,
// inspects sampled DOM text for secret leaks, and evaluates configured temporal
// JS predicates for the given turn. Returns any violations detected on this turn.
func (m *InvariantMonitor) CheckTurn(ctx context.Context, turn int) []InvariantViolation {
	if m == nil {
		return nil
	}

	var turnViolations []InvariantViolation
	checksThisTurn := 0

	// 1. Drain buffered CDP runtime events under lock.
	m.mu.Lock()
	m.lastTurn = turn
	exceptions := m.pendingExceptions
	m.pendingExceptions = nil
	consoleErrs := m.pendingConsoleErrs
	m.pendingConsoleErrs = nil
	secretLeaks := m.pendingSecretLeaks
	m.pendingSecretLeaks = nil
	m.mu.Unlock()

	if m.cfg.NoUncaughtExceptions {
		checksThisTurn++
		for _, ex := range exceptions {
			turnViolations = append(turnViolations, InvariantViolation{
				Kind:    InvariantUncaughtException,
				Name:    "no_uncaught_exceptions",
				Turn:    turn,
				Message: ex.message,
				Source:  "cdp_runtime",
				URL:     ex.url,
			})
		}
	}

	if m.cfg.NoConsoleErrors {
		checksThisTurn++
		for _, ce := range consoleErrs {
			turnViolations = append(turnViolations, InvariantViolation{
				Kind:    InvariantConsoleError,
				Name:    "no_console_errors",
				Turn:    turn,
				Message: ce.message,
				Source:  "console",
			})
		}
	}

	// 2. Secret leak checks (console/exception leaks + sampled document.body.innerText).
	if m.cfg.NoSecretLeaks && m.secrets != nil && len(m.secrets.Names()) > 0 {
		checksThisTurn++
		for _, leak := range secretLeaks {
			turnViolations = append(turnViolations, InvariantViolation{
				Kind:    InvariantSecretLeak,
				Name:    "no_secret_leaks",
				Turn:    turn,
				Message: leak.message,
				Source:  leak.source,
				URL:     leak.url,
			})
		}

		if m.domSampler != nil && (ctx != nil || !isDefaultDOMSampler(m.domSampler)) {
			if domText, err := m.domSampler(ctx); err == nil && domText != "" {
				if leaked := detectLeakedSecrets(m.secrets, domText); len(leaked) > 0 {
					snippet := redactedSnippetAroundMarker(m.secrets.RedactString(domText), leaked[0], maxViolationSnippet)
					turnViolations = append(turnViolations, InvariantViolation{
						Kind:    InvariantSecretLeak,
						Name:    "no_secret_leaks",
						Turn:    turn,
						Message: fmt.Sprintf("secret(s) [%s] leaked in DOM text: %s", strings.Join(leaked, ", "), snippet),
						Source:  "dom",
					})
				}
			}
		}
	}

	// 3. Evaluate declarative JS temporal predicates.
	for i, pred := range m.cfg.Predicates {
		m.mu.Lock()
		st := m.predicateStates[i]
		m.mu.Unlock()

		if pred.Kind == PredicateEventually && (st.satisfied || st.expired) {
			continue
		}

		checksThisTurn++
		name := strings.TrimSpace(pred.Name)
		if name == "" {
			name = fmt.Sprintf("predicate_%d", i+1)
		}

		switch pred.Kind {
		case PredicateAlways:
			ok, err := m.evalPredicate(ctx, pred.JSExpr)
			if err != nil {
				turnViolations = append(turnViolations, InvariantViolation{
					Kind:    InvariantPredicateAlways,
					Name:    name,
					Turn:    turn,
					Message: fmt.Sprintf("always predicate %q evaluation failed: %s", name, truncateText(m.redact(err.Error()), maxViolationSnippet)),
					Source:  "js_predicate",
				})
			} else if !ok {
				turnViolations = append(turnViolations, InvariantViolation{
					Kind:    InvariantPredicateAlways,
					Name:    name,
					Turn:    turn,
					Message: fmt.Sprintf("always predicate %q evaluated to false (expr: %s)", name, truncateText(m.redact(pred.JSExpr), maxViolationSnippet)),
					Source:  "js_predicate",
				})
			}

		case PredicateEventually:
			ok, err := m.evalPredicate(ctx, pred.JSExpr)

			m.mu.Lock()
			st = m.predicateStates[i]
			st.evalCount++
			if err != nil {
				st.lastErr = truncateText(m.redact(err.Error()), maxViolationSnippet)
			} else if ok {
				st.satisfied = true
				st.satisfiedTurn = turn
				st.lastErr = ""
			}
			expired := !st.satisfied && pred.WithinTurns > 0 && (st.evalCount >= pred.WithinTurns || turn >= pred.WithinTurns)
			if expired {
				st.expired = true
			}
			m.predicateStates[i] = st
			m.mu.Unlock()

			if expired {
				msg := fmt.Sprintf("eventually predicate %q was not satisfied within %d turn(s) (expr: %s)", name, pred.WithinTurns, truncateText(m.redact(pred.JSExpr), maxViolationSnippet))
				if st.lastErr != "" {
					msg += "; last error: " + st.lastErr
				}
				turnViolations = append(turnViolations, InvariantViolation{
					Kind:    InvariantPredicateEventually,
					Name:    name,
					Turn:    turn,
					Message: msg,
					Source:  "js_predicate",
				})
			}

		default:
			turnViolations = append(turnViolations, InvariantViolation{
				Kind:    InvariantPredicateAlways,
				Name:    name,
				Turn:    turn,
				Message: fmt.Sprintf("unknown temporal predicate kind %q for %q", pred.Kind, name),
				Source:  "js_predicate",
			})
		}
	}

	m.mu.Lock()
	m.checksRun += checksThisTurn
	m.violations = append(m.violations, turnViolations...)
	m.mu.Unlock()

	if len(turnViolations) == 0 {
		return nil
	}
	out := make([]InvariantViolation, len(turnViolations))
	copy(out, turnViolations)
	return out
}

// Finalize flushes any trailing CDP events, checks all unresolved "eventually"
// predicates at end-of-run, and returns the aggregate InvariantReport.
// Finalize is idempotent.
func (m *InvariantMonitor) Finalize() InvariantReport {
	if m == nil {
		return InvariantReport{Passed: true}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Drain any late-arriving CDP events that landed after the final CheckTurn.
	if m.cfg.NoUncaughtExceptions && len(m.pendingExceptions) > 0 {
		m.checksRun++
		for _, ex := range m.pendingExceptions {
			m.violations = append(m.violations, InvariantViolation{
				Kind:    InvariantUncaughtException,
				Name:    "no_uncaught_exceptions",
				Turn:    m.lastTurn,
				Message: ex.message,
				Source:  "cdp_runtime",
				URL:     ex.url,
			})
		}
		m.pendingExceptions = nil
	}
	if m.cfg.NoConsoleErrors && len(m.pendingConsoleErrs) > 0 {
		m.checksRun++
		for _, ce := range m.pendingConsoleErrs {
			m.violations = append(m.violations, InvariantViolation{
				Kind:    InvariantConsoleError,
				Name:    "no_console_errors",
				Turn:    m.lastTurn,
				Message: ce.message,
				Source:  "console",
			})
		}
		m.pendingConsoleErrs = nil
	}
	if m.cfg.NoSecretLeaks && len(m.pendingSecretLeaks) > 0 {
		m.checksRun++
		for _, leak := range m.pendingSecretLeaks {
			m.violations = append(m.violations, InvariantViolation{
				Kind:    InvariantSecretLeak,
				Name:    "no_secret_leaks",
				Turn:    m.lastTurn,
				Message: leak.message,
				Source:  leak.source,
				URL:     leak.url,
			})
		}
		m.pendingSecretLeaks = nil
	}

	// Verify that every "eventually" predicate was satisfied before run end.
	for i, pred := range m.cfg.Predicates {
		if pred.Kind != PredicateEventually {
			continue
		}
		st := m.predicateStates[i]
		if st.satisfied || st.expired {
			continue
		}
		m.checksRun++
		st.expired = true
		m.predicateStates[i] = st

		name := strings.TrimSpace(pred.Name)
		if name == "" {
			name = fmt.Sprintf("predicate_%d", i+1)
		}
		var msg string
		if pred.WithinTurns > 0 {
			msg = fmt.Sprintf("eventually predicate %q was not satisfied before run ended (within_turns=%d, checks=%d, expr: %s)", name, pred.WithinTurns, st.evalCount, truncateText(m.redact(pred.JSExpr), maxViolationSnippet))
		} else {
			msg = fmt.Sprintf("eventually predicate %q was never satisfied before run ended (checks=%d, expr: %s)", name, st.evalCount, truncateText(m.redact(pred.JSExpr), maxViolationSnippet))
		}
		if st.lastErr != "" {
			msg += "; last error: " + st.lastErr
		}
		m.violations = append(m.violations, InvariantViolation{
			Kind:    InvariantPredicateEventually,
			Name:    name,
			Turn:    m.lastTurn,
			Message: msg,
			Source:  "js_predicate",
		})
	}

	var violations []InvariantViolation
	if len(m.violations) > 0 {
		violations = make([]InvariantViolation, len(m.violations))
		copy(violations, m.violations)
	}
	return InvariantReport{
		Passed:     len(violations) == 0,
		Violations: violations,
		ChecksRun:  m.checksRun,
	}
}

func (m *InvariantMonitor) evalPredicate(ctx context.Context, expr string) (bool, error) {
	if strings.TrimSpace(expr) == "" {
		return false, fmt.Errorf("empty JS expression")
	}
	if m.jsEvaluator == nil {
		return false, fmt.Errorf("no JS evaluator configured")
	}
	return m.jsEvaluator(ctx, expr)
}

func (m *InvariantMonitor) redact(s string) string {
	if m.secrets == nil {
		return s
	}
	return m.secrets.RedactString(s)
}

func defaultSampleDOMText(ctx context.Context) (string, error) {
	if ctx == nil {
		return "", fmt.Errorf("nil browser context")
	}
	evalCtx, cancel := context.WithTimeout(ctx, invariantEvalTimeout)
	defer cancel()

	js := fmt.Sprintf(`document.body ? document.body.innerText.slice(0, %d) : ""`, maxDOMSampleBytes)
	return chromedp.Run(evalCtx, chromedp.Evaluate[string](js))
}

func defaultEvalJSPredicate(ctx context.Context, expr string) (bool, error) {
	if ctx == nil {
		return false, fmt.Errorf("nil browser context")
	}
	evalCtx, cancel := context.WithTimeout(ctx, invariantEvalTimeout)
	defer cancel()

	trimmed := strings.TrimRight(strings.TrimSpace(expr), ";")
	js := fmt.Sprintf(`Boolean((%s))`, trimmed)
	return chromedp.Run(evalCtx, chromedp.Evaluate[bool](js))
}

func isDefaultDOMSampler(fn func(context.Context) (string, error)) bool {
	return fmt.Sprintf("%p", fn) == fmt.Sprintf("%p", defaultSampleDOMText)
}

// detectLeakedSecrets returns the sorted names of any secrets from store whose
// raw or encoded variants appear in text. Raw secret values are never returned.
func detectLeakedSecrets(store *SecretStore, text string) []string {
	if store == nil || len(store.pairs) == 0 || text == "" {
		return nil
	}
	found := make(map[string]bool)
	for _, p := range store.pairs {
		if p.raw != "" && strings.Contains(text, p.raw) {
			name := strings.TrimSuffix(strings.TrimPrefix(p.replacement, "[REDACTED:"), "]")
			if name != "" {
				found[name] = true
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	names := make([]string, 0, len(found))
	for name := range found {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func formatExceptionDetails(d *runtime.ExceptionDetails) string {
	if d == nil {
		return "uncaught exception"
	}
	var parts []string
	if t := strings.TrimSpace(d.Text); t != "" {
		parts = append(parts, t)
	}
	if d.Exception != nil {
		if exText := strings.TrimSpace(extractRemoteObjectText(d.Exception)); exText != "" {
			if len(parts) == 0 || !strings.Contains(exText, parts[0]) {
				parts = append(parts, exText)
			} else {
				parts[0] = exText
			}
		}
	}
	if len(parts) == 0 {
		return "uncaught exception"
	}
	msg := strings.Join(parts, ": ")
	if d.URL != "" {
		msg = fmt.Sprintf("%s (%s:%d:%d)", msg, d.URL, d.LineNumber+1, d.ColumnNumber+1)
	}
	return msg
}

func formatConsoleArgs(args []*runtime.RemoteObject) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, arg := range args {
		if s := strings.TrimSpace(extractRemoteObjectText(arg)); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func extractRemoteObjectText(obj *runtime.RemoteObject) string {
	if obj == nil {
		return ""
	}
	if len(obj.Value) > 0 {
		var str string
		if err := json.Unmarshal(obj.Value, &str); err == nil {
			return str
		}
		return string(obj.Value)
	}
	if obj.Description != "" {
		return obj.Description
	}
	if obj.UnserializableValue != "" {
		return string(obj.UnserializableValue)
	}
	if obj.Preview != nil {
		var props []string
		for _, p := range obj.Preview.Properties {
			if p != nil {
				props = append(props, fmt.Sprintf("%s=%s", p.Name, p.Value))
			}
		}
		if len(props) > 0 {
			return fmt.Sprintf("%s{%s}", obj.Preview.Description, strings.Join(props, ", "))
		}
		return obj.Preview.Description
	}
	return string(obj.Type)
}

func redactedSnippetAroundMarker(redactedText, secretName string, maxLen int) string {
	marker := fmt.Sprintf("[REDACTED:%s]", secretName)
	idx := strings.Index(redactedText, marker)
	if idx < 0 {
		return truncateText(strings.TrimSpace(redactedText), maxLen)
	}
	start := idx - 40
	if start < 0 {
		start = 0
	}
	end := idx + len(marker) + 40
	if end > len(redactedText) {
		end = len(redactedText)
	}
	snippet := strings.Join(strings.Fields(redactedText[start:end]), " ")
	if start > 0 {
		snippet = "..." + snippet
	}
	if end < len(redactedText) {
		snippet += "..."
	}
	return truncateText(snippet, maxLen)
}

func truncateText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
