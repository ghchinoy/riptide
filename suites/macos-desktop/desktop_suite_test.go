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

package macosdesktop_test

import (
	"testing"

	"github.com/ghchinoy/riptide/pkg/suite"
)

func TestMacOSDesktopShowcaseManifest(t *testing.T) {
	m, err := suite.LoadTarget("suite.json", "")
	if err != nil {
		t.Fatalf("LoadTarget(suite.json) failed: %v", err)
	}
	if m.Driver != "macos" || !m.Video || !m.UseAXT {
		t.Errorf("manifest flags = (driver=%q, video=%v, axt=%v), want (macos, true, true)", m.Driver, m.Video, m.UseAXT)
	}
	if len(m.Scenarios) != 3 {
		t.Fatalf("loaded %d scenarios, want 3", len(m.Scenarios))
	}

	wantTargets := map[string]string{
		"calculator_arithmetic":  "com.apple.calculator",
		"elvish_random_phrase":   "com.mithlond.Mithlond.Elvish",
		"watcher_settings_modal": "wtf.ghc.watcher",
	}
	for _, sc := range m.Scenarios {
		if want, ok := wantTargets[sc.ID]; !ok {
			t.Errorf("unexpected scenario ID %q", sc.ID)
		} else if sc.TargetApp != want {
			t.Errorf("scenario %s target_app = %q, want %q", sc.ID, sc.TargetApp, want)
		}
		if len(sc.Outcomes) < 2 {
			t.Errorf("scenario %s resolved %d Then steps, want >= 2", sc.ID, len(sc.Outcomes))
		}
	}

	smoke, err := suite.LoadTarget("suite.json", "@smoke")
	if err != nil {
		t.Fatalf("LoadTarget(@smoke) failed: %v", err)
	}
	if len(smoke.Scenarios) != 1 || smoke.Scenarios[0].ID != "calculator_arithmetic" {
		t.Errorf("@smoke filter returned %+v, want [calculator_arithmetic]", smoke.Scenarios)
	}
}
