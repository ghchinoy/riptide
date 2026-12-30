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

package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnv(t *testing.T) {
	// Create a temp directory for tests
	tempDir := t.TempDir()
	envPath := filepath.Join(tempDir, ".env")

	envContent := `
# This is a comment
KEY1=value1
KEY2="value2"
KEY3='value3'
  KEY4  =  spaced_value  
EMPTY=
=invalid
`
	if err := os.WriteFile(envPath, []byte(envContent), 0644); err != nil {
		t.Fatalf("failed to write test env file: %v", err)
	}

	// Make sure keys are unset
	_ = os.Unsetenv("KEY1")
	_ = os.Unsetenv("KEY2")
	_ = os.Unsetenv("KEY3")
	_ = os.Unsetenv("KEY4")
	_ = os.Unsetenv("PRE_EXISTING")

	// Set a pre-existing env var
	t.Setenv("PRE_EXISTING", "original")

	// Test non-existent file
	err := LoadEnv(filepath.Join(tempDir, "does-not-exist.env"))
	if err != nil {
		t.Errorf("LoadEnv should return nil for non-existent file, got %v", err)
	}

	// Write PRE_EXISTING to the env file as well to test it's not overwritten
	appendContent := "\nPRE_EXISTING=new_value\n"
	f, err := os.OpenFile(envPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("failed to open test env file: %v", err)
	}
	if _, err := f.WriteString(appendContent); err != nil {
		t.Fatalf("failed to append to test env file: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("failed to close test env file: %v", err)
	}

	// Load the env file
	err = LoadEnv(envPath)
	if err != nil {
		t.Errorf("LoadEnv returned error: %v", err)
	}

	tests := map[string]string{
		"KEY1":         "value1",
		"KEY2":         "value2",
		"KEY3":         "value3",
		"KEY4":         "spaced_value",
		"PRE_EXISTING": "original",
	}

	for k, want := range tests {
		got := os.Getenv(k)
		if got != want {
			t.Errorf("For %s, expected %q, got %q", k, want, got)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	// Setup mock directories
	tempDir := t.TempDir()

	// Create XDG_CONFIG_HOME
	xdgDir := filepath.Join(tempDir, "config")
	if err := os.MkdirAll(filepath.Join(xdgDir, "riptide"), 0755); err != nil {
		t.Fatalf("failed to create xdg dir: %v", err)
	}
	xdgEnv := filepath.Join(xdgDir, "riptide", ".env")
	if err := os.WriteFile(xdgEnv, []byte("XDG_KEY=xdg_val\n"), 0644); err != nil {
		t.Fatalf("failed to write xdg env: %v", err)
	}

	// Create local .env
	cwd, _ := os.Getwd()
	localEnv := filepath.Join(cwd, ".env")
	// Make sure we clean up if we write to it
	defer func() { _ = os.Remove(localEnv) }()
	if err := os.WriteFile(localEnv, []byte("LOCAL_KEY=local_val\n"), 0644); err != nil {
		t.Fatalf("failed to write local env: %v", err)
	}

	_ = os.Unsetenv("LOCAL_KEY")
	_ = os.Unsetenv("XDG_KEY")

	t.Setenv("XDG_CONFIG_HOME", xdgDir)

	LoadConfig()

	if os.Getenv("LOCAL_KEY") != "local_val" {
		t.Errorf("LOCAL_KEY not loaded, got %q", os.Getenv("LOCAL_KEY"))
	}
	if os.Getenv("XDG_KEY") != "xdg_val" {
		t.Errorf("XDG_KEY not loaded, got %q", os.Getenv("XDG_KEY"))
	}
}
