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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/ghchinoy/riptide/pkg/gherkin"
)

// LoadTarget loads a SuiteManifest from a .feature file, a directory of
// .feature files (walked recursively in sorted order), or a .json suite
// manifest (resolving any relative .feature references).
//
// When tagFilter is non-empty, scenarios are filtered using Cucumber tag
// expression syntax via pkg/gherkin.FilterScenarios.
func LoadTarget(path string, tagFilter string) (*SuiteManifest, error) {
	cleaned := filepath.Clean(path)
	info, err := os.Stat(cleaned)
	if err != nil {
		return nil, fmt.Errorf("stat suite target %q: %w", path, err)
	}

	if info.IsDir() {
		return loadFeatureDir(cleaned, tagFilter)
	}

	switch strings.ToLower(filepath.Ext(cleaned)) {
	case ".feature":
		return loadSingleFeature(cleaned, tagFilter)
	case ".json":
		return loadJSONManifest(cleaned, tagFilter)
	default:
		return nil, fmt.Errorf("unsupported suite target %q: expected .feature, .json, or directory", path)
	}
}

// ExpandMatrix expands a SuiteManifest into the ordered Cartesian product of
// (models x thinking_levels x scenarios). When overrideModels or
// overrideThinkingLevels contain non-empty entries, they replace the manifest's
// configured values.
func ExpandMatrix(m *SuiteManifest, overrideModels, overrideThinkingLevels []string) []MatrixCase {
	if m == nil || len(m.Scenarios) == 0 {
		return nil
	}

	models := filterNonEmpty(overrideModels)
	if len(models) == 0 {
		models = filterNonEmpty(m.Models)
	}
	if len(models) == 0 {
		models = []string{""}
	}

	levels := filterNonEmpty(overrideThinkingLevels)
	if len(levels) == 0 {
		levels = filterNonEmpty(m.ThinkingLevels)
	}
	if len(levels) == 0 {
		levels = []string{"LOW"}
	}
	for i, lvl := range levels {
		levels[i] = strings.ToUpper(lvl)
	}

	defaultTurns := m.DefaultMaxTurns
	if defaultTurns <= 0 {
		defaultTurns = DefaultMaxTurns
	}

	cases := make([]MatrixCase, 0, len(models)*len(levels)*len(m.Scenarios))
	for _, model := range models {
		for _, lvl := range levels {
			for _, sc := range m.Scenarios {
				turns := sc.MaxTurns
				if turns <= 0 {
					turns = defaultTurns
				}
				cases = append(cases, MatrixCase{
					Model:         model,
					ThinkingLevel: lvl,
					Scenario:      sc,
					MaxTurns:      turns,
				})
			}
		}
	}
	return cases
}

func loadSingleFeature(path string, tagFilter string) (*SuiteManifest, error) {
	doc, err := gherkin.ParseFile(path)
	if err != nil {
		return nil, err
	}
	matched, err := gherkin.FilterScenarios(doc.Scenarios, gherkin.FilterOptions{
		Tags: tagFilter,
	})
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(doc.FeatureName)
	if name == "" {
		name = fileStem(path)
	}

	seen := make(map[string]int, len(matched))
	scenarios := make([]ScenarioDef, 0, len(matched))
	for _, gs := range matched {
		id := uniqueID(slugify(gs.Name), seen)
		scenarios = append(scenarios, scenarioFromGherkin(id, gs.Name, path, gs, ScenarioDef{}))
	}

	return &SuiteManifest{
		Name:            name,
		Description:     doc.FeatureDescription,
		DefaultMaxTurns: DefaultMaxTurns,
		Scenarios:       scenarios,
	}, nil
}

func loadFeatureDir(dir string, tagFilter string) (*SuiteManifest, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".feature") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk feature directory %q: %w", dir, err)
	}
	slices.Sort(files)

	if len(files) == 0 {
		return nil, fmt.Errorf("no .feature files found in directory %q", dir)
	}

	seen := make(map[string]int)
	var scenarios []ScenarioDef
	for _, f := range files {
		doc, err := gherkin.ParseFile(f)
		if err != nil {
			return nil, err
		}
		matched, err := gherkin.FilterScenarios(doc.Scenarios, gherkin.FilterOptions{
			Tags: tagFilter,
		})
		if err != nil {
			return nil, err
		}
		prefix := slugify(fileStem(f))
		for _, gs := range matched {
			baseID := prefix + "_" + slugify(gs.Name)
			id := uniqueID(baseID, seen)
			scenarios = append(scenarios, scenarioFromGherkin(id, gs.Name, f, gs, ScenarioDef{}))
		}
	}

	name := filepath.Base(dir)
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = "features"
	}

	return &SuiteManifest{
		Name:            name,
		DefaultMaxTurns: DefaultMaxTurns,
		Scenarios:       scenarios,
	}, nil
}

func loadJSONManifest(path string, tagFilter string) (*SuiteManifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read suite manifest %q: %w", path, err)
	}
	var manifest SuiteManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("parse suite manifest %q: %w", path, err)
	}
	if strings.TrimSpace(manifest.Name) == "" {
		return nil, fmt.Errorf("suite manifest %q missing required field \"name\"", path)
	}
	if len(manifest.Scenarios) == 0 {
		return nil, fmt.Errorf("suite manifest %q has no scenarios", path)
	}
	if err := manifest.Invariants.Validate(); err != nil {
		return nil, fmt.Errorf("suite manifest %q: %w", path, err)
	}
	if manifest.DefaultMaxTurns <= 0 {
		manifest.DefaultMaxTurns = DefaultMaxTurns
	}

	// Validate tagFilter early even if all scenarios are inline.
	if strings.TrimSpace(tagFilter) != "" {
		if _, err := gherkin.FilterScenarios(nil, gherkin.FilterOptions{Tags: tagFilter}); err != nil {
			return nil, err
		}
	}

	baseDir := filepath.Dir(path)
	seen := make(map[string]int)
	resolved := make([]ScenarioDef, 0, len(manifest.Scenarios))

	for i, sc := range manifest.Scenarios {
		if err := sc.Invariants.Validate(); err != nil {
			return nil, fmt.Errorf("suite manifest %q scenario[%d] (%q): %w", path, i, sc.ID, err)
		}

		if strings.TrimSpace(sc.Feature) == "" {
			if strings.TrimSpace(sc.Prompt) == "" {
				return nil, fmt.Errorf("suite manifest %q scenario[%d] (%q): must specify either \"prompt\" or \"feature\"", path, i, sc.ID)
			}
			inlineTags := parseInlineTags(sc.Tags)
			if len(sc.ResolvedTags) > 0 {
				inlineTags = sc.ResolvedTags
			}
			if strings.TrimSpace(tagFilter) != "" {
				probe, err := gherkin.FilterScenarios([]gherkin.Scenario{{Name: sc.Name, Tags: inlineTags}}, gherkin.FilterOptions{Tags: tagFilter})
				if err != nil {
					return nil, err
				}
				if len(probe) == 0 {
					continue
				}
			}
			if sc.ID != "" {
				sc.ID = uniqueID(sc.ID, seen)
			} else {
				sc.ID = uniqueID(slugify(sc.Name), seen)
			}
			if len(inlineTags) > 0 && len(sc.ResolvedTags) == 0 {
				sc.ResolvedTags = inlineTags
			}
			resolved = append(resolved, sc)
			continue
		}

		featurePath := sc.Feature
		if !filepath.IsAbs(featurePath) {
			featurePath = filepath.Join(baseDir, featurePath)
		}
		featurePath = filepath.Clean(featurePath)

		doc, err := gherkin.ParseFile(featurePath)
		if err != nil {
			return nil, fmt.Errorf("suite manifest %q scenario[%d] (%q): %w", path, i, sc.ID, err)
		}

		ownMatched, err := gherkin.FilterScenarios(doc.Scenarios, gherkin.FilterOptions{
			Scenario: sc.Scenario,
			Tags:     sc.Tags,
		})
		if err != nil {
			return nil, fmt.Errorf("suite manifest %q scenario[%d] (%q): %w", path, i, sc.ID, err)
		}
		if len(ownMatched) == 0 {
			return nil, fmt.Errorf("suite manifest %q scenario[%d] (%q): no scenarios matched (feature=%q, scenario=%q, tags=%q)",
				path, i, sc.ID, sc.Feature, sc.Scenario, sc.Tags)
		}

		matched := ownMatched
		if strings.TrimSpace(tagFilter) != "" {
			matched, err = gherkin.FilterScenarios(ownMatched, gherkin.FilterOptions{Tags: tagFilter})
			if err != nil {
				return nil, err
			}
			if len(matched) == 0 {
				continue
			}
		}

		single := len(ownMatched) == 1 && len(matched) == 1
		for _, gs := range matched {
			var id, name string
			if single && sc.ID != "" {
				id = uniqueID(sc.ID, seen)
			} else if sc.ID != "" {
				id = uniqueID(sc.ID+":"+slugify(gs.Name), seen)
			} else {
				id = uniqueID(slugify(gs.Name), seen)
			}
			if single && sc.Name != "" {
				name = sc.Name
			} else {
				name = gs.Name
			}
			resolved = append(resolved, scenarioFromGherkin(id, name, sc.Feature, gs, sc))
		}
	}

	manifest.Scenarios = resolved
	return &manifest, nil
}

func scenarioFromGherkin(id, name, featureRef string, gs gherkin.Scenario, template ScenarioDef) ScenarioDef {
	out := ScenarioDef{
		ID:                       id,
		Name:                     name,
		Prompt:                   gherkin.CompilePrompt(gs),
		Feature:                  featureRef,
		Scenario:                 gs.Name,
		Tags:                     template.Tags,
		Driver:                   template.Driver,
		DriverCmd:                template.DriverCmd,
		TargetApp:                template.TargetApp,
		Video:                    template.Video,
		MaxTurns:                 template.MaxTurns,
		UseTestserver:            template.UseTestserver,
		AllowConsequentialWebMCP: template.AllowConsequentialWebMCP,
		Assertions:               template.Assertions,
		Invariants:               template.Invariants,
		ResolvedTags:             slices.Clone(gs.Tags),
		Outcomes:                 slices.Clone(gs.OutcomeSteps()),
		FeatureURI:               gs.URI,
	}
	return out
}

func parseInlineTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for tok := range strings.FieldsSeq(raw) {
		if strings.HasPrefix(tok, "@") {
			out = append(out, tok)
		}
	}
	return out
}

func filterNonEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	var out []string
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func fileStem(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func slugify(s string) string {
	var b strings.Builder
	prevUnderscore := true // avoid leading underscore
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevUnderscore = false
		} else if !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.TrimRight(b.String(), "_")
	if out == "" {
		return "scenario"
	}
	return out
}

func uniqueID(base string, seen map[string]int) string {
	count := seen[base]
	seen[base] = count + 1
	if count == 0 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, count+1)
}
