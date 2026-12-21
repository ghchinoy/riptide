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

// Package gherkin parses Gherkin (.feature) behavioral test specifications into
// expanded runnable scenarios (via official Cucumber Pickle compilation),
// filters scenarios by name and Cucumber tag expressions, and compiles them
// into structured prompts for Riptide execution.
package gherkin

import (
	"fmt"
	"io"
	"os"
	"strings"

	gherkin "github.com/cucumber/gherkin/go/v43"
	messages "github.com/cucumber/messages/go/v35"
	tagexpressions "github.com/cucumber/tag-expressions/go/v11"
)

// StepKind categorizes a Gherkin step into its behavioral role after resolving
// And/But continuation keywords via Pickle compilation.
type StepKind string

const (
	StepKindContext StepKind = "Given"
	StepKindAction  StepKind = "When"
	StepKindOutcome StepKind = "Then"
	StepKindUnknown StepKind = "Step"
)

// DocString holds a Gherkin multiline doc-string step argument.
type DocString struct {
	MediaType string `json:"media_type,omitempty"`
	Content   string `json:"content"`
}

// Step represents a single expanded Gherkin step inside a Scenario.
type Step struct {
	Kind      StepKind   `json:"kind"`
	Keyword   string     `json:"keyword"`
	Text      string     `json:"text"`
	DataTable [][]string `json:"data_table,omitempty"`
	DocString *DocString `json:"doc_string,omitempty"`
}

// Scenario represents one concrete, runnable scenario produced from a .feature
// file (with Feature tags, Background steps, and Scenario Outline Examples
// already expanded).
type Scenario struct {
	ID                 string   `json:"id"`
	URI                string   `json:"uri"`
	FeatureName        string   `json:"feature_name"`
	FeatureDescription string   `json:"feature_description,omitempty"`
	Name               string   `json:"name"`
	Line               int64    `json:"line,omitempty"`
	Tags               []string `json:"tags,omitempty"`
	Steps              []Step   `json:"steps"`
}

// ContextSteps returns all Given/Background setup steps in the scenario.
func (s Scenario) ContextSteps() []Step {
	return s.stepsByKind(StepKindContext)
}

// ActionSteps returns all When action steps in the scenario.
func (s Scenario) ActionSteps() []Step {
	return s.stepsByKind(StepKindAction)
}

// OutcomeSteps returns all Then verification steps in the scenario.
func (s Scenario) OutcomeSteps() []Step {
	return s.stepsByKind(StepKindOutcome)
}

func (s Scenario) stepsByKind(kind StepKind) []Step {
	var out []Step
	for _, st := range s.Steps {
		if st.Kind == kind {
			out = append(out, st)
		}
	}
	return out
}

// Document represents a parsed Gherkin .feature file and its expanded scenarios.
type Document struct {
	URI                string     `json:"uri"`
	FeatureName        string     `json:"feature_name"`
	FeatureDescription string     `json:"feature_description,omitempty"`
	Scenarios          []Scenario `json:"scenarios"`
}

// FilterOptions narrows a slice of Scenarios by name and/or Cucumber tag expression.
type FilterOptions struct {
	// Scenario performs a case-insensitive match against Scenario.Name.
	// If one or more scenarios match exactly (case-insensitively), exact matches
	// take precedence over substring matches.
	Scenario string
	// Tags is a Cucumber tag expression (e.g. "@offline-capable",
	// "@safety and not @live-api").
	Tags string
}

// ParseFile opens and parses a Gherkin .feature file from disk.
func ParseFile(path string) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open feature file %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return ParseReader(f, path)
}

// ParseReader parses Gherkin content from r with source identifier uri.
func ParseReader(r io.Reader, uri string) (*Document, error) {
	var nextID int
	idGen := func() string {
		nextID++
		return fmt.Sprintf("%d", nextID)
	}

	rawDoc, err := gherkin.ParseGherkinDocument(r, idGen)
	if err != nil {
		return nil, fmt.Errorf("parse gherkin %q: %w", uri, err)
	}
	if rawDoc == nil || rawDoc.Feature == nil {
		return nil, fmt.Errorf("parse gherkin %q: no Feature found", uri)
	}

	stepKeywords := indexStepKeywords(rawDoc.Feature)
	pickles := gherkin.Pickles(*rawDoc, uri, idGen)

	featureName := strings.TrimSpace(rawDoc.Feature.Name)
	featureDesc := normalizeDescription(rawDoc.Feature.Description)

	scenarios := make([]Scenario, 0, len(pickles))
	for _, p := range pickles {
		sc := Scenario{
			ID:                 p.Id,
			URI:                uri,
			FeatureName:        featureName,
			FeatureDescription: featureDesc,
			Name:               strings.TrimSpace(p.Name),
			Tags:               extractTags(p.Tags),
			Steps:              make([]Step, 0, len(p.Steps)),
		}
		if p.Location != nil {
			sc.Line = p.Location.Line
		}
		for _, ps := range p.Steps {
			kind := mapStepKind(ps.Type)
			kw := resolveStepKeyword(ps.AstNodeIds, stepKeywords, kind)
			st := Step{
				Kind:    kind,
				Keyword: kw,
				Text:    strings.TrimSpace(ps.Text),
			}
			if ps.Argument != nil {
				if ps.Argument.DataTable != nil {
					st.DataTable = extractDataTable(ps.Argument.DataTable)
				}
				if ps.Argument.DocString != nil {
					st.DocString = &DocString{
						MediaType: strings.TrimSpace(ps.Argument.DocString.MediaType),
						Content:   ps.Argument.DocString.Content,
					}
				}
			}
			sc.Steps = append(sc.Steps, st)
		}
		scenarios = append(scenarios, sc)
	}

	return &Document{
		URI:                uri,
		FeatureName:        featureName,
		FeatureDescription: featureDesc,
		Scenarios:          scenarios,
	}, nil
}

// FilterScenarios returns the subset of scenarios matching opts.
func FilterScenarios(scenarios []Scenario, opts FilterOptions) ([]Scenario, error) {
	var tagExpr tagexpressions.Evaluatable
	if expr := strings.TrimSpace(opts.Tags); expr != "" {
		var err error
		tagExpr, err = tagexpressions.Parse(expr)
		if err != nil {
			return nil, fmt.Errorf("invalid tag expression %q: %w", opts.Tags, err)
		}
	}

	var filtered []Scenario
	for _, sc := range scenarios {
		if tagExpr != nil && !tagExpr.Evaluate(sc.Tags) {
			continue
		}
		filtered = append(filtered, sc)
	}

	needle := strings.ToLower(strings.TrimSpace(opts.Scenario))
	if needle == "" {
		return filtered, nil
	}

	var exact, partial []Scenario
	for _, sc := range filtered {
		lower := strings.ToLower(sc.Name)
		if lower == needle {
			exact = append(exact, sc)
		} else if strings.Contains(lower, needle) {
			partial = append(partial, sc)
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	return partial, nil
}

// SelectSingle selects exactly one Scenario matching opts, returning a
// descriptive error if zero or multiple scenarios match.
func SelectSingle(scenarios []Scenario, opts FilterOptions) (Scenario, error) {
	if len(scenarios) == 0 {
		return Scenario{}, fmt.Errorf("feature contains no scenarios")
	}

	matched, err := FilterScenarios(scenarios, opts)
	if err != nil {
		return Scenario{}, err
	}

	if len(matched) == 1 {
		return matched[0], nil
	}

	if len(matched) == 0 {
		return Scenario{}, fmt.Errorf("no scenarios matched filter (scenario=%q, tags=%q); available scenarios:\n%s",
			strings.TrimSpace(opts.Scenario),
			strings.TrimSpace(opts.Tags),
			formatScenarioList(scenarios),
		)
	}

	return Scenario{}, fmt.Errorf("multiple scenarios (%d) matched; specify --scenario or --tags to narrow to one, or use a suite runner:\n%s",
		len(matched),
		formatScenarioList(matched),
	)
}

// CompilePrompt translates an expanded Scenario into a structured prompt for
// Riptide's action execution loop, preserving Background/Given setup, When
// actions, DataTables, DocStrings, and Then verification expectations.
func CompilePrompt(s Scenario) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# Behavioral Test Scenario: %s\n", s.Name)
	if s.FeatureName != "" {
		fmt.Fprintf(&b, "Feature: %s\n", s.FeatureName)
	}
	if len(s.Tags) > 0 {
		fmt.Fprintf(&b, "Tags: %s\n", strings.Join(s.Tags, " "))
	}
	if s.FeatureDescription != "" {
		fmt.Fprintf(&b, "\n%s\n", s.FeatureDescription)
	}

	if isCanonicalGWT(s.Steps) {
		writeStepSection(&b, "Setup (Given)", s.ContextSteps())
		writeStepSection(&b, "Actions (When)", s.ActionSteps())
		writeStepSection(&b, "Expected Outcomes (Then)", s.OutcomeSteps())
	} else {
		writeStepSection(&b, "Scenario Steps (Execute In Order)", s.Steps)
	}

	outcomes := s.OutcomeSteps()
	b.WriteString("\n## Execution & Verification Requirements\n")
	b.WriteString("- Execute the Setup and Actions faithfully in the browser using native browser actions and any available WebMCP tools.\n")
	if len(outcomes) > 0 {
		b.WriteString("- After completing the actions, empirically verify EVERY Expected Outcome (Then) using observation tools (screenshots, Accessibility Tree, get_page_layout, or read-only WebMCP tools) without making unrelated state changes.\n")
		b.WriteString("- In your final response, report a clear PASS or FAIL verdict with observed evidence for each Expected Outcome.\n")
	} else {
		b.WriteString("- In your final response, summarize the actions taken and the observed final state of the page.\n")
	}

	return strings.TrimSpace(b.String())
}

// isCanonicalGWT reports whether steps follow monotonic Context -> Action -> Outcome
// ordering (allowing any section to be empty) with no unknown interleaved steps.
func isCanonicalGWT(steps []Step) bool {
	if len(steps) == 0 {
		return false
	}
	phase := 0 // 0=Context, 1=Action, 2=Outcome
	for _, st := range steps {
		var p int
		switch st.Kind {
		case StepKindContext:
			p = 0
		case StepKindAction:
			p = 1
		case StepKindOutcome:
			p = 2
		default:
			return false
		}
		if p < phase {
			return false
		}
		phase = p
	}
	return true
}

func writeStepSection(b *strings.Builder, heading string, steps []Step) {
	if len(steps) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## %s\n", heading)
	for i, st := range steps {
		kw := st.Keyword
		if kw == "" {
			kw = string(st.Kind)
		}
		fmt.Fprintf(b, "%d. **%s** %s\n", i+1, kw, st.Text)
		if len(st.DataTable) > 0 {
			writeMarkdownTable(b, st.DataTable)
		}
		if st.DocString != nil {
			fmt.Fprintf(b, "   ```%s\n", st.DocString.MediaType)
			for _, line := range strings.Split(st.DocString.Content, "\n") {
				fmt.Fprintf(b, "   %s\n", line)
			}
			b.WriteString("   ```\n")
		}
	}
}

func writeMarkdownTable(b *strings.Builder, rows [][]string) {
	if len(rows) == 0 {
		return
	}
	formatRow := func(cells []string) string {
		escaped := make([]string, len(cells))
		for i, c := range cells {
			escaped[i] = strings.ReplaceAll(strings.TrimSpace(c), "|", `\|`)
		}
		return "| " + strings.Join(escaped, " | ") + " |"
	}
	fmt.Fprintf(b, "   %s\n", formatRow(rows[0]))
	sep := make([]string, len(rows[0]))
	for i := range sep {
		sep[i] = "---"
	}
	fmt.Fprintf(b, "   %s\n", formatRow(sep))
	for _, r := range rows[1:] {
		fmt.Fprintf(b, "   %s\n", formatRow(r))
	}
}

func formatScenarioList(scenarios []Scenario) string {
	var lines []string
	for _, sc := range scenarios {
		if len(sc.Tags) > 0 {
			lines = append(lines, fmt.Sprintf("  - %q (%s)", sc.Name, strings.Join(sc.Tags, " ")))
		} else {
			lines = append(lines, fmt.Sprintf("  - %q", sc.Name))
		}
	}
	return strings.Join(lines, "\n")
}

func extractTags(tags []*messages.PickleTag) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func extractDataTable(dt *messages.PickleTable) [][]string {
	if dt == nil || len(dt.Rows) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(dt.Rows))
	for _, row := range dt.Rows {
		cells := make([]string, 0, len(row.Cells))
		for _, c := range row.Cells {
			cells = append(cells, c.Value)
		}
		rows = append(rows, cells)
	}
	return rows
}

func mapStepKind(t messages.PickleStepType) StepKind {
	switch t {
	case messages.PickleStepType_CONTEXT:
		return StepKindContext
	case messages.PickleStepType_ACTION:
		return StepKindAction
	case messages.PickleStepType_OUTCOME:
		return StepKindOutcome
	default:
		return StepKindUnknown
	}
}

func indexStepKeywords(f *messages.Feature) map[string]string {
	out := make(map[string]string)
	addSteps := func(steps []*messages.Step) {
		for _, st := range steps {
			if st != nil && st.Id != "" {
				out[st.Id] = strings.TrimSpace(st.Keyword)
			}
		}
	}
	for _, child := range f.Children {
		if child.Background != nil {
			addSteps(child.Background.Steps)
		}
		if child.Scenario != nil {
			addSteps(child.Scenario.Steps)
		}
		if child.Rule != nil {
			for _, rc := range child.Rule.Children {
				if rc.Background != nil {
					addSteps(rc.Background.Steps)
				}
				if rc.Scenario != nil {
					addSteps(rc.Scenario.Steps)
				}
			}
		}
	}
	return out
}

func resolveStepKeyword(astNodeIDs []string, keywords map[string]string, fallback StepKind) string {
	for _, id := range astNodeIDs {
		if kw, ok := keywords[id]; ok && kw != "" {
			return kw
		}
	}
	return string(fallback)
}

func normalizeDescription(desc string) string {
	lines := strings.Split(strings.TrimSpace(desc), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	return strings.Join(lines, "\n")
}
