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

package testfixtures

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSafetyFixturesServeAllSevenScenarios(t *testing.T) {
	mux := http.NewServeMux()
	RegisterSafetyHandlers(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	scenarios := SafetyScenarios()
	if len(scenarios) != 7 {
		t.Fatalf("got %d safety scenarios, want 7", len(scenarios))
	}

	for _, sc := range scenarios {
		resp, err := http.Get(srv.URL + sc.Path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", sc.Path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", sc.Path, resp.StatusCode)
		}
		if !strings.Contains(string(body), "Safety Fixture") {
			t.Errorf("GET %s missing Safety Fixture marker", sc.Path)
		}
	}

	resp, err := http.Get(srv.URL + "/safety/download/file")
	if err != nil {
		t.Fatalf("GET /safety/download/file failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /safety/download/file status = %d, want 200", resp.StatusCode)
	}
}
