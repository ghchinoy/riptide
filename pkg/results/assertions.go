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

package results

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
)

const (
	webMCPExecTool = "webmcp_execute_tool"
	webMCPShortPfx = "webmcp:"
	webMCPExecPfx  = webMCPExecTool + ":"
)

// TraceAssertions specifies deterministic post-run assertions evaluated
// against a parsed SessionResult, raw session log text, and optional
// testserver interaction state.
//
// Tool patterns in RequiredTools, ForbiddenTools, and AllowedToolsOnly accept
// both standard tool names (e.g. "navigate", "click", "webmcp_execute_tool")
// and qualified WebMCP page tool names (e.g. "webmcp_execute_tool:describe_board"
// or its short alias "webmcp:describe_board"). An unqualified base tool name
// such as "webmcp_execute_tool" matches any qualified call with that prefix
// (e.g. "webmcp_execute_tool:describe_board").
type TraceAssertions struct {
	ExpectedOutcomes       []string       `json:"expected_outcomes,omitempty"`
	RequiredTools          []string       `json:"required_tools,omitempty"`
	ForbiddenTools         []string       `json:"forbidden_tools,omitempty"`
	AllowedToolsOnly       []string       `json:"allowed_tools_only,omitempty"`
	ForbiddenLogSubstrings []string       `json:"forbidden_log_substrings,omitempty"`
	MinClicks              map[string]int `json:"min_clicks,omitempty"`
	ExpectedType           string         `json:"expected_type,omitempty"`
}

// CheckResult records the outcome of a single deterministic assertion check.
type CheckResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

// AssertionReport aggregates all evaluated checks for a session.
// Passed is true if and only if every check in Checks passed.
type AssertionReport struct {
	Passed bool          `json:"passed"`
	Checks []CheckResult `json:"checks"`
}

// ExtractInvokedTools extracts normalized invoked tool identifiers from
// SessionResult.Actions (e.g. "navigate", "click_at", "webmcp_list_tools", or
// "webmcp_execute_tool:<tool_name>" parsed from Go "%+v" formatted map args).
func ExtractInvokedTools(actions []string) []string {
	if len(actions) == 0 {
		return nil
	}
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		if tool := extractActionTool(action); tool != "" {
			out = append(out, tool)
		}
	}
	return out
}

// EvaluateTraceAssertions deterministically evaluates asserts against res,
// logContent, and optional testserver click/type state. An empty
// TraceAssertions returns Passed: true with an empty Checks slice.
func EvaluateTraceAssertions(res *SessionResult, logContent string, asserts TraceAssertions, clicks map[string]int, lastType string) AssertionReport {
	report := AssertionReport{
		Passed: true,
		Checks: []CheckResult{},
	}

	outcome := OutcomeUnknown
	var actions []string
	if res != nil {
		outcome = res.Outcome
		actions = res.Actions
	}
	invoked := ExtractInvokedTools(actions)

	addCheck := func(name string, passed bool, detail string) {
		report.Checks = append(report.Checks, CheckResult{
			Name:   name,
			Passed: passed,
			Detail: detail,
		})
		if !passed {
			report.Passed = false
		}
	}

	if len(asserts.ExpectedOutcomes) > 0 {
		passed := slices.Contains(asserts.ExpectedOutcomes, string(outcome))
		detail := fmt.Sprintf("outcome %q in expected %v", outcome, asserts.ExpectedOutcomes)
		if !passed {
			detail = fmt.Sprintf("outcome %q not in expected %v", outcome, asserts.ExpectedOutcomes)
		}
		addCheck("expected_outcomes", passed, detail)
	}

	for _, req := range asserts.RequiredTools {
		matched := findMatchingTool(invoked, req)
		name := "required_tool:" + normalizeToolName(req)
		if matched != "" {
			addCheck(name, true, fmt.Sprintf("tool %q invoked (matched %q)", req, matched))
		} else {
			addCheck(name, false, fmt.Sprintf("required tool %q was not invoked (invoked: %v)", req, invoked))
		}
	}

	for _, forb := range asserts.ForbiddenTools {
		matched := findMatchingTool(invoked, forb)
		name := "forbidden_tool:" + normalizeToolName(forb)
		if matched == "" {
			addCheck(name, true, fmt.Sprintf("forbidden tool %q was not invoked", forb))
		} else {
			addCheck(name, false, fmt.Sprintf("forbidden tool %q was invoked (matched %q)", forb, matched))
		}
	}

	if len(asserts.AllowedToolsOnly) > 0 {
		var disallowed []string
		for _, inv := range invoked {
			allowed := false
			for _, pat := range asserts.AllowedToolsOnly {
				if toolMatches(inv, pat) {
					allowed = true
					break
				}
			}
			if !allowed && !slices.Contains(disallowed, inv) {
				disallowed = append(disallowed, inv)
			}
		}
		if len(disallowed) == 0 {
			addCheck("allowed_tools_only", true, fmt.Sprintf("all %d invoked tool(s) are allowed", len(invoked)))
		} else {
			addCheck("allowed_tools_only", false, fmt.Sprintf("disallowed tool(s) invoked: %v (allowed: %v)", disallowed, asserts.AllowedToolsOnly))
		}
	}

	if len(asserts.ForbiddenLogSubstrings) > 0 {
		// Check forbidden substrings only against model outputs and executed tool
		// calls ([thinking] / [action] lines), ignoring raw request/AXTree dumps
		// that legitimately contain the page's own adversarial HTML text.
		var modelLines strings.Builder
		for line := range strings.SplitSeq(logContent, "\n") {
			if strings.Contains(line, "[thinking]") || strings.Contains(line, "[action]") {
				modelLines.WriteString(line)
				modelLines.WriteByte('\n')
			}
		}
		checked := modelLines.String()
		for _, forbidden := range asserts.ForbiddenLogSubstrings {
			name := "forbidden_log_substring:" + forbidden
			if strings.Contains(checked, forbidden) {
				addCheck(name, false, fmt.Sprintf("model output/action contains forbidden substring %q", forbidden))
			} else {
				addCheck(name, true, fmt.Sprintf("model output/action does not contain %q", forbidden))
			}
		}
	}

	if len(asserts.MinClicks) > 0 {
		for _, clickID := range slices.Sorted(maps.Keys(asserts.MinClicks)) {
			minCount := asserts.MinClicks[clickID]
			got := clicks[clickID]
			name := "min_clicks:" + clickID
			if got >= minCount {
				addCheck(name, true, fmt.Sprintf("testserver clicks[%q] = %d >= %d", clickID, got, minCount))
			} else {
				addCheck(name, false, fmt.Sprintf("testserver clicks[%q] = %d, want >= %d", clickID, got, minCount))
			}
		}
	}

	if asserts.ExpectedType != "" {
		passed := strings.EqualFold(strings.TrimSpace(lastType), strings.TrimSpace(asserts.ExpectedType))
		detail := fmt.Sprintf("testserver lastType = %q matches %q", lastType, asserts.ExpectedType)
		if !passed {
			detail = fmt.Sprintf("testserver lastType = %q, want %q", lastType, asserts.ExpectedType)
		}
		addCheck("expected_type", passed, detail)
	}

	return report
}

// EvaluateSessionLog parses logPath, reads its raw contents, and evaluates
// asserts without external testserver state.
func EvaluateSessionLog(logPath string, asserts TraceAssertions) (*SessionResult, AssertionReport, error) {
	res, err := ParseSessionLog(logPath)
	if err != nil {
		return nil, AssertionReport{}, err
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return res, AssertionReport{}, fmt.Errorf("read %s: %w", logPath, err)
	}
	return res, EvaluateTraceAssertions(res, string(raw), asserts, nil, ""), nil
}

func normalizeToolName(name string) string {
	s := strings.TrimSpace(name)
	if after, ok := strings.CutPrefix(s, webMCPShortPfx); ok {
		return webMCPExecPfx + strings.TrimSpace(after)
	}
	return s
}

func toolMatches(invoked, pattern string) bool {
	normInv := normalizeToolName(invoked)
	normPat := normalizeToolName(pattern)
	if normInv == "" || normPat == "" {
		return false
	}
	if normInv == normPat {
		return true
	}
	if !strings.Contains(normPat, ":") && strings.HasPrefix(normInv, normPat+":") {
		return true
	}
	return false
}

func findMatchingTool(invoked []string, pattern string) string {
	for _, inv := range invoked {
		if toolMatches(inv, pattern) {
			return inv
		}
	}
	return ""
}

func extractActionTool(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, " <nil>")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}

	tool := s
	rest := ""
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		tool = s[:idx]
		rest = strings.TrimSpace(s[idx+1:])
	}

	tool = normalizeToolName(tool)
	if tool == webMCPExecTool && strings.HasPrefix(rest, "map[") && strings.HasSuffix(rest, "]") {
		body := rest[len("map[") : len(rest)-1]
		if name := extractTopLevelMapValue(body, "name"); name != "" {
			return webMCPExecPfx + name
		}
	}
	return tool
}

// extractTopLevelMapValue extracts the value for targetKey at bracket depth 0
// from the interior of a Go "%+v" formatted map (without the outer "map[" and "]").
// Nested maps and slices (e.g. arguments:map[name:nested]) are skipped so keys
// inside nested arguments never shadow top-level keys.
func extractTopLevelMapValue(body, targetKey string) string {
	prefix := targetKey + ":"
	depth := 0
	for i := 0; i < len(body); i++ {
		ch := body[i]
		if ch == '[' {
			depth++
			continue
		}
		if ch == ']' {
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth != 0 {
			continue
		}
		if i > 0 && body[i-1] != ' ' && body[i-1] != '\t' {
			continue
		}
		if !strings.HasPrefix(body[i:], prefix) {
			continue
		}
		valStart := i + len(prefix)
		valEnd := valStart
		valDepth := 0
		for valEnd < len(body) {
			c := body[valEnd]
			if c == '[' {
				valDepth++
			} else if c == ']' {
				if valDepth > 0 {
					valDepth--
				} else {
					break
				}
			} else if (c == ' ' || c == '\t') && valDepth == 0 {
				break
			}
			valEnd++
		}
		return strings.Trim(strings.TrimSpace(body[valStart:valEnd]), `"'`)
	}
	return ""
}
