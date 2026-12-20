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

package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSessionSecrets(t *testing.T) {
	t.Run("empty_returns_nil", func(t *testing.T) {
		store, err := loadSessionSecrets(nil, nil, nil)
		if err != nil || store != nil {
			t.Fatalf("loadSessionSecrets(nil) = (%v, %v), want (nil, nil)", store, err)
		}
	})

	t.Run("raw_file_and_env_sources", func(t *testing.T) {
		secretFile := filepath.Join(t.TempDir(), "api.txt")
		if err := os.WriteFile(secretFile, []byte("file-secret-val\r\n"), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		t.Setenv("TEST_RIPTIDE_ENV_SECRET", "env-secret-val")
		t.Setenv("TEST_RIPTIDE_SHORTHAND", "shorthand-val")

		store, err := loadSessionSecrets(
			[]string{"INLINE_KEY=inline=with=equals"},
			[]string{"FILE_KEY=" + secretFile},
			[]string{"MAPPED_ENV=TEST_RIPTIDE_ENV_SECRET", "TEST_RIPTIDE_SHORTHAND"},
		)
		if err != nil {
			t.Fatalf("loadSessionSecrets failed: %v", err)
		}
		got, _, err := store.ResolveString("{{secret:INLINE_KEY}}|{{secret:FILE_KEY}}|{{secret:MAPPED_ENV}}|{{secret:TEST_RIPTIDE_SHORTHAND}}")
		if err != nil {
			t.Fatalf("ResolveString failed: %v", err)
		}
		want := "inline=with=equals|file-secret-val|env-secret-val|shorthand-val"
		if got != want {
			t.Errorf("resolved secrets = %q, want %q", got, want)
		}
	})

	t.Run("errors_on_duplicate_or_missing_env", func(t *testing.T) {
		if _, err := loadSessionSecrets([]string{"A=1", "A=2"}, nil, nil); err == nil {
			t.Error("duplicate secret name succeeded, want error")
		}
		if _, err := loadSessionSecrets(nil, nil, []string{"MISSING_KEY=RIPTIDE_DEFINITELY_UNSET_VAR"}); err == nil {
			t.Error("unset env var succeeded, want error")
		}
		if _, err := loadSessionSecrets([]string{"NOEQUALS"}, nil, nil); err == nil {
			t.Error("malformed --secret succeeded, want error")
		}
	})
}
