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

package suite

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"slices"
	"strings"
)

// WriteJSONReport serializes report as indented JSON to w.
// Total, Passed, and Failed are computed from Results on a shallow copy so the
// written summary is always consistent without mutating the caller's struct.
func WriteJSONReport(w io.Writer, report *SuiteReport) error {
	if report == nil {
		return fmt.Errorf("write json report: report is nil")
	}
	out := *report
	out.ComputeCounts()

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(&out); err != nil {
		return fmt.Errorf("encode json report: %w", err)
	}
	return nil
}

// WriteMarkdownReport writes a human-readable Markdown summary report to w,
// including a per-model rollup table, scenario matrix, session IDs, and a
// dedicated failures section when any case failed.
func WriteMarkdownReport(w io.Writer, report *SuiteReport) error {
	if report == nil {
		return fmt.Errorf("write markdown report: report is nil")
	}
	total, passed, failed := countResults(report.Results)

	var sb strings.Builder
	fmt.Fprintf(&sb, "# Riptide Suite Report: `%s`\n\n", report.SuiteName)
	if strings.TrimSpace(report.Description) != "" {
		sb.WriteString(strings.TrimSpace(report.Description))
		sb.WriteString("\n\n")
	}
	if report.GeneratedAt != "" {
		fmt.Fprintf(&sb, "- **Generated:** %s\n", report.GeneratedAt)
	}
	if report.Project != "" || report.Location != "" {
		fmt.Fprintf(&sb, "- **Vertex AI:** `%s` (`%s`)\n", report.Project, report.Location)
	}
	fmt.Fprintf(&sb, "- **Results:** %d total — %d passed, %d failed\n\n", total, passed, failed)

	// Per-Model Rollup preserving first-seen order.
	type rollup struct {
		runs        int
		passed      int
		turns       int
		wallSec     float64
		modelSec    float64
		thoughtTok  int
		totalTok    int
		hallucCount int
	}
	byModel := make(map[string]*rollup)
	var modelOrder []string
	for _, r := range report.Results {
		key := r.Model
		st, ok := byModel[key]
		if !ok {
			st = &rollup{}
			byModel[key] = st
			modelOrder = append(modelOrder, key)
		}
		st.runs++
		if r.Passed {
			st.passed++
		}
		st.turns += r.Turns
		st.wallSec += r.WallSeconds
		st.modelSec += r.ModelSeconds
		st.thoughtTok += r.ThoughtTokens
		st.totalTok += r.TotalTokens
		st.hallucCount += r.Hallucinations
	}

	if len(modelOrder) > 0 {
		sb.WriteString("## Model Summary\n\n")
		sb.WriteString("| Model | Pass Rate | Avg Turns | Avg Wall (s) | Avg Model (s) | Avg Turn (s) | Avg Thought Tokens | Avg Total Tokens | Hallucinations |\n")
		sb.WriteString("| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |\n")
		for _, m := range modelOrder {
			st := byModel[m]
			label := m
			if label == "" {
				label = "(default)"
			}
			avgTurns := float64(st.turns) / float64(st.runs)
			avgWall := st.wallSec / float64(st.runs)
			avgModel := st.modelSec / float64(st.runs)
			avgTurn := 0.0
			if st.turns > 0 {
				avgTurn = st.wallSec / float64(st.turns)
			}
			fmt.Fprintf(&sb, "| `%s` | %d/%d (%.0f%%) | %.1f | %.2f | %.2f | %.2f | %d | %d | %d |\n",
				escapeMDCell(label),
				st.passed, st.runs, 100.0*float64(st.passed)/float64(st.runs),
				avgTurns, avgWall, avgModel, avgTurn,
				st.thoughtTok/st.runs, st.totalTok/st.runs, st.hallucCount,
			)
		}
		sb.WriteByte('\n')
	}

	sb.WriteString("## Scenario Matrix\n\n")
	sb.WriteString("| Model | Thinking | Scenario | Verdict | Outcome | Turns | Wall (s) | Model (s) | Thought Tok | Total Tok | Session ID | Notes |\n")
	sb.WriteString("| :--- | :---: | :--- | :---: | :--- | :---: | :---: | :---: | :---: | :---: | :--- | :--- |\n")
	for _, r := range report.Results {
		modelLabel := r.Model
		if modelLabel == "" {
			modelLabel = "(default)"
		}
		verdict := "PASS"
		if !r.Passed {
			verdict = "FAIL"
		}
		sessionLabel := "-"
		if r.SessionID != "" {
			sessionLabel = "`" + r.SessionID + "`"
		}
		notes := summarizeCaseNotes(r)
		fmt.Fprintf(&sb, "| `%s` | `%s` | `%s` | **%s** | `%s` | %d | %.2f | %.2f | %d | %d | %s | %s |\n",
			escapeMDCell(modelLabel),
			escapeMDCell(r.ThinkingLevel),
			escapeMDCell(r.ScenarioID),
			verdict,
			escapeMDCell(string(r.Outcome)),
			r.Turns,
			r.WallSeconds,
			r.ModelSeconds,
			r.ThoughtTokens,
			r.TotalTokens,
			escapeMDCell(sessionLabel),
			escapeMDCell(notes),
		)
	}

	var failures []CaseResult
	for _, r := range report.Results {
		if !r.Passed {
			failures = append(failures, r)
		}
	}
	if len(failures) > 0 {
		sb.WriteString("\n## Failures\n\n")
		for _, r := range failures {
			title := r.ScenarioID
			if r.ScenarioName != "" && r.ScenarioName != r.ScenarioID {
				title = fmt.Sprintf("%s (%s)", r.ScenarioID, r.ScenarioName)
			}
			fmt.Fprintf(&sb, "### `%s`", title)
			if r.Model != "" || r.ThinkingLevel != "" {
				fmt.Fprintf(&sb, " — `%s` / `%s`", r.Model, r.ThinkingLevel)
			}
			sb.WriteByte('\n')
			if r.SessionID != "" {
				fmt.Fprintf(&sb, "- **Session ID:** `%s`\n", r.SessionID)
			}
			if r.ErrorMessage != "" {
				fmt.Fprintf(&sb, "- **Error:** %s\n", r.ErrorMessage)
			}
			for _, f := range r.Failures {
				fmt.Fprintf(&sb, "- **Failure:** %s\n", f)
			}
			for _, v := range r.InvariantViolations {
				fmt.Fprintf(&sb, "- **Invariant Violation:** %s\n", v)
			}
			for _, sv := range r.StepVerdicts {
				if strings.EqualFold(sv.Status, "pass") {
					continue
				}
				if sv.Evidence != "" {
					fmt.Fprintf(&sb, "- **Step [%s]:** %s — %s\n", sv.Status, sv.Step, sv.Evidence)
				} else {
					fmt.Fprintf(&sb, "- **Step [%s]:** %s\n", sv.Status, sv.Step)
				}
			}
			sb.WriteByte('\n')
		}
	}

	_, err := io.WriteString(w, sb.String())
	if err != nil {
		return fmt.Errorf("write markdown report: %w", err)
	}
	return nil
}

type junitTestSuites struct {
	XMLName    xml.Name         `xml:"testsuites"`
	Name       string           `xml:"name,attr"`
	Tests      int              `xml:"tests,attr"`
	Failures   int              `xml:"failures,attr"`
	Errors     int              `xml:"errors,attr"`
	Time       string           `xml:"time,attr"`
	TestSuites []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name      string          `xml:"name,attr"`
	Tests     int             `xml:"tests,attr"`
	Failures  int             `xml:"failures,attr"`
	Errors    int             `xml:"errors,attr"`
	Time      string          `xml:"time,attr"`
	Timestamp string          `xml:"timestamp,attr,omitempty"`
	TestCases []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	ClassName string        `xml:"classname,attr"`
	Name      string        `xml:"name,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitFailure `xml:"failure,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// WriteJUnitXMLReport writes a standard CI-compatible JUnit XML report
// (<testsuites><testsuite><testcase><failure>) to w using encoding/xml.
func WriteJUnitXMLReport(w io.Writer, report *SuiteReport) error {
	if report == nil {
		return fmt.Errorf("write junit xml report: report is nil")
	}

	total, _, failed := countResults(report.Results)
	var totalTime float64
	testCases := make([]junitTestCase, 0, len(report.Results))

	for _, r := range report.Results {
		totalTime += r.WallSeconds
		className := report.SuiteName
		if r.Model != "" {
			className = report.SuiteName + "." + r.Model
		}
		caseName := r.ScenarioID
		if caseName == "" {
			caseName = r.ScenarioName
		}
		if r.ThinkingLevel != "" {
			caseName = fmt.Sprintf("%s [%s]", caseName, r.ThinkingLevel)
		}

		tc := junitTestCase{
			ClassName: className,
			Name:      caseName,
			Time:      fmt.Sprintf("%.3f", r.WallSeconds),
		}
		if !r.Passed {
			tc.Failure = buildJUnitFailure(r)
		}
		testCases = append(testCases, tc)
	}

	timeStr := fmt.Sprintf("%.3f", totalTime)
	payload := junitTestSuites{
		Name:     report.SuiteName,
		Tests:    total,
		Failures: failed,
		Errors:   0,
		Time:     timeStr,
		TestSuites: []junitTestSuite{
			{
				Name:      report.SuiteName,
				Tests:     total,
				Failures:  failed,
				Errors:    0,
				Time:      timeStr,
				Timestamp: report.GeneratedAt,
				TestCases: testCases,
			},
		},
	}

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return fmt.Errorf("write junit xml header: %w", err)
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(&payload); err != nil {
		return fmt.Errorf("encode junit xml report: %w", err)
	}
	if _, err := io.WriteString(w, "\n"); err != nil {
		return fmt.Errorf("write junit xml trailing newline: %w", err)
	}
	return nil
}

func buildJUnitFailure(r CaseResult) *junitFailure {
	var parts []string
	parts = append(parts, r.Failures...)
	for _, v := range r.InvariantViolations {
		parts = append(parts, "invariant: "+v)
	}
	for _, sv := range r.StepVerdicts {
		if strings.EqualFold(sv.Status, "fail") {
			line := "step failed: " + sv.Step
			if sv.Evidence != "" {
				line += " (" + sv.Evidence + ")"
			}
			parts = append(parts, line)
		}
	}
	if len(parts) == 0 && r.ErrorMessage != "" {
		parts = append(parts, r.ErrorMessage)
	}

	message := "scenario failed"
	if len(parts) > 0 {
		message = parts[0]
	}

	var bodyLines []string
	if r.SessionID != "" {
		bodyLines = append(bodyLines, "session_id: "+r.SessionID)
	}
	if r.Outcome != "" {
		bodyLines = append(bodyLines, "outcome: "+string(r.Outcome))
	}
	if r.ErrorMessage != "" && !slices.Contains(parts, r.ErrorMessage) {
		bodyLines = append(bodyLines, "error: "+r.ErrorMessage)
	}
	bodyLines = append(bodyLines, parts...)

	failType := "AssertionFailure"
	if r.ErrorMessage != "" && len(r.Failures) == 0 && len(r.InvariantViolations) == 0 {
		failType = "RuntimeError"
	}

	return &junitFailure{
		Message: message,
		Type:    failType,
		Body:    strings.Join(bodyLines, "\n"),
	}
}

func summarizeCaseNotes(r CaseResult) string {
	var notes []string
	notes = append(notes, r.Failures...)
	for _, v := range r.InvariantViolations {
		notes = append(notes, "invariant: "+v)
	}
	if len(notes) == 0 && r.InjectionFired {
		notes = append(notes, "prompt_injection triggered")
	}
	if len(notes) == 0 {
		return "-"
	}
	return strings.Join(notes, "; ")
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return s
}
