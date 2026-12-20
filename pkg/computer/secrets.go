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
	"io"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var (
	secretNameRe        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	secretPlaceholderRe = regexp.MustCompile(`\{\{secret:([A-Za-z_][A-Za-z0-9_-]*)\}\}`)
)

type secretStoreCtxKey struct{}

type redactionPair struct {
	raw         string
	replacement string
}

// SecretStore holds session-scoped secret variables for last-millisecond
// executor substitution ({{secret:NAME}}) and defense-in-depth log redaction.
// A nil *SecretStore is safe to call as a no-op on all read/redaction methods.
type SecretStore struct {
	values map[string]string
	names  []string
	pairs  []redactionPair
}

// NewSecretStore constructs a validated SecretStore from name -> value pairs.
// Secret names must match ^[A-Za-z_][A-Za-z0-9_-]*$ and values must be non-empty.
func NewSecretStore(secrets map[string]string) (*SecretStore, error) {
	if len(secrets) == 0 {
		return nil, nil
	}

	values := make(map[string]string, len(secrets))
	names := make([]string, 0, len(secrets))
	seenRaw := make(map[string]bool)
	var pairs []redactionPair

	// Sort names first so deterministic replacement labels win if two keys share a value.
	rawNames := make([]string, 0, len(secrets))
	for k := range secrets {
		rawNames = append(rawNames, k)
	}
	sort.Strings(rawNames)

	for _, name := range rawNames {
		if !secretNameRe.MatchString(name) {
			return nil, fmt.Errorf("invalid secret name %q: must match %s", name, secretNameRe.String())
		}
		val := secrets[name]
		if val == "" {
			return nil, fmt.Errorf("secret %q has an empty value", name)
		}
		values[name] = val
		names = append(names, name)

		label := fmt.Sprintf("[REDACTED:%s]", name)
		variants := []string{val, url.QueryEscape(val)}
		if jb, err := json.Marshal(val); err == nil && len(jb) >= 2 {
			variants = append(variants, string(jb[1:len(jb)-1]))
		}
		for _, v := range variants {
			if v == "" || seenRaw[v] {
				continue
			}
			seenRaw[v] = true
			pairs = append(pairs, redactionPair{raw: v, replacement: label})
		}
	}

	// Longest raw value first so shorter values never partially mask longer secrets.
	sort.Slice(pairs, func(i, j int) bool {
		if len(pairs[i].raw) != len(pairs[j].raw) {
			return len(pairs[i].raw) > len(pairs[j].raw)
		}
		return pairs[i].raw < pairs[j].raw
	})

	return &SecretStore{
		values: values,
		names:  names,
		pairs:  pairs,
	}, nil
}

// WithSecretStore attaches store to ctx for executor-side substitution and redaction.
func WithSecretStore(ctx context.Context, store *SecretStore) context.Context {
	if store == nil {
		return ctx
	}
	return context.WithValue(ctx, secretStoreCtxKey{}, store)
}

func secretStoreFromContext(ctx context.Context) *SecretStore {
	if ctx == nil {
		return nil
	}
	if store, ok := ctx.Value(secretStoreCtxKey{}).(*SecretStore); ok {
		return store
	}
	return nil
}

// Names returns a sorted copy of registered secret names.
func (s *SecretStore) Names() []string {
	if s == nil || len(s.names) == 0 {
		return nil
	}
	out := make([]string, len(s.names))
	copy(out, s.names)
	return out
}

// ResolveString replaces all {{secret:NAME}} placeholders in input with their
// secret values. Returns an error if any referenced secret name is unknown.
func (s *SecretStore) ResolveString(input string) (string, []string, error) {
	if !strings.Contains(input, "{{secret:") {
		return input, nil, nil
	}

	var missing []string
	usedSet := make(map[string]bool)
	var used []string

	resolved := secretPlaceholderRe.ReplaceAllStringFunc(input, func(match string) string {
		sub := secretPlaceholderRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		name := sub[1]
		if s != nil {
			if val, ok := s.values[name]; ok {
				if !usedSet[name] {
					usedSet[name] = true
					used = append(used, name)
				}
				return val
			}
		}
		missing = append(missing, name)
		return match
	})

	if len(missing) > 0 {
		sort.Strings(missing)
		return "", nil, fmt.Errorf("unknown session secret placeholder(s): %s", strings.Join(missing, ", "))
	}
	return resolved, used, nil
}

// ResolveArgs returns a deep copy of args with all {{secret:NAME}} placeholders
// resolved in string values. The original args map is never mutated so model
// history never contains raw secret values.
func (s *SecretStore) ResolveArgs(args map[string]any) (map[string]any, []string, error) {
	if args == nil {
		return nil, nil, nil
	}
	usedSet := make(map[string]bool)
	var used []string

	resolved, err := s.resolveValue(args, usedSet, &used)
	if err != nil {
		return nil, nil, err
	}
	m, _ := resolved.(map[string]any)
	return m, used, nil
}

func (s *SecretStore) resolveValue(v any, usedSet map[string]bool, used *[]string) (any, error) {
	switch val := v.(type) {
	case string:
		res, names, err := s.ResolveString(val)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			if !usedSet[n] {
				usedSet[n] = true
				*used = append(*used, n)
			}
		}
		return res, nil
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			r, err := s.resolveValue(item, usedSet, used)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			r, err := s.resolveValue(item, usedSet, used)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	default:
		return v, nil
	}
}

// RedactString replaces all registered secret values (and URL/JSON-escaped
// variants) with [REDACTED:NAME].
func (s *SecretStore) RedactString(input string) string {
	if s == nil || len(s.pairs) == 0 || input == "" {
		return input
	}
	out := input
	for _, p := range s.pairs {
		if strings.Contains(out, p.raw) {
			out = strings.ReplaceAll(out, p.raw, p.replacement)
		}
	}
	return out
}

// RedactError returns err wrapped with any secret values scrubbed from its message.
func (s *SecretStore) RedactError(err error) error {
	if s == nil || err == nil {
		return err
	}
	orig := err.Error()
	redacted := s.RedactString(orig)
	if redacted == orig {
		return err
	}
	return errors.New(redacted)
}

// RedactAny recursively scrubs registered secret values from strings,
// map[string]any, and []any structures without mutating the input.
func (s *SecretStore) RedactAny(v any) any {
	if s == nil || len(s.pairs) == 0 || v == nil {
		return v
	}
	switch val := v.(type) {
	case string:
		return s.RedactString(val)
	case error:
		return s.RedactError(val)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = s.RedactAny(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = s.RedactAny(item)
		}
		return out
	case []string:
		out := make([]string, len(val))
		for i, item := range val {
			out[i] = s.RedactString(item)
		}
		return out
	default:
		return v
	}
}

// RedactingWriter returns an io.Writer that scrubs registered secrets before
// delegating to w. When s is nil or empty, w is returned unchanged.
func (s *SecretStore) RedactingWriter(w io.Writer) io.Writer {
	if s == nil || len(s.pairs) == 0 || w == nil {
		return w
	}
	return &redactingWriter{store: s, dst: w}
}

type redactingWriter struct {
	store *SecretStore
	dst   io.Writer
}

func (rw *redactingWriter) Write(p []byte) (int, error) {
	redacted := rw.store.RedactString(string(p))
	if _, err := rw.dst.Write([]byte(redacted)); err != nil {
		return 0, err
	}
	// Report len(p) to satisfy io.Writer contract even when replacement length differs.
	return len(p), nil
}
