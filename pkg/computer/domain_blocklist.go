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
	"fmt"
	"net/url"
	"strings"
)

type domainBlocklistCtxKey struct{}

// DomainBlockedError is returned by Execute when a navigation target matches
// a configured --block-domain rule.
type DomainBlockedError struct {
	Action  string
	URL     string
	Host    string
	Pattern string
}

func (e *DomainBlockedError) Error() string {
	return fmt.Sprintf("navigation blocked: %s to host %q is disallowed by blocklist pattern %q", e.Action, e.Host, e.Pattern)
}

type blockPattern struct {
	raw        string
	exact      string // exact lowercase host (e.g. "evil.example.com")
	subSuffix  string // ".ads.example.com" for "*.ads.example.com" (subdomains only)
	bothDomain string // "ads.example.com" for ".ads.example.com" (apex + subdomains)
}

// DomainBlocklist evaluates navigation URLs against exact and wildcard domain
// patterns. A nil *DomainBlocklist is safe to call and blocks nothing.
type DomainBlocklist struct {
	patterns []blockPattern
}

// NewDomainBlocklist parses and validates a slice of domain blocklist patterns.
// Supported forms:
//   - Exact host: "evil.example.com" (matches evil.example.com only)
//   - Wildcard subdomain: "*.ads.example.com" (matches foo.ads.example.com and
//     a.b.ads.example.com, not ads.example.com or notads.example.com)
//   - Leading-dot domain: ".ads.example.com" (matches ads.example.com and any subdomain)
//
// Patterns are case-insensitive; optional URL schemes and trailing dots/slashes
// are rejected or normalized cleanly so misconfigured flags fail fast.
func NewDomainBlocklist(rawPatterns []string) (*DomainBlocklist, error) {
	if len(rawPatterns) == 0 {
		return nil, nil
	}

	parsed := make([]blockPattern, 0, len(rawPatterns))
	seen := make(map[string]bool, len(rawPatterns))
	for _, raw := range rawPatterns {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" {
			return nil, fmt.Errorf("invalid --block-domain pattern %q: cannot be empty", raw)
		}
		if strings.Contains(p, "://") {
			u, err := url.Parse(p)
			if err != nil || u.Hostname() == "" {
				return nil, fmt.Errorf("invalid --block-domain pattern %q: could not parse host", raw)
			}
			p = strings.ToLower(u.Hostname())
		}
		p = strings.TrimSuffix(p, ".")
		if p == "" || strings.ContainsAny(p, "/\\ \t\r\n") {
			return nil, fmt.Errorf("invalid --block-domain pattern %q: must be a domain or wildcard (e.g. evil.example.com or *.ads.example.com)", raw)
		}
		// Strip accidental port on exact host (not IPv6).
		if strings.Count(p, ":") == 1 {
			if host, _, ok := strings.Cut(p, ":"); ok && host != "" {
				p = host
			}
		}

		var bp blockPattern
		bp.raw = strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(p, "*."):
			base := strings.TrimPrefix(p, "*.")
			if base == "" || strings.Contains(base, "*") || strings.HasPrefix(base, ".") {
				return nil, fmt.Errorf("invalid --block-domain wildcard %q: expected *.example.com", raw)
			}
			bp.subSuffix = "." + base
		case strings.HasPrefix(p, "."):
			base := strings.TrimPrefix(p, ".")
			if base == "" || strings.Contains(base, "*") || strings.HasPrefix(base, ".") {
				return nil, fmt.Errorf("invalid --block-domain pattern %q: expected .example.com", raw)
			}
			bp.bothDomain = base
		default:
			if strings.Contains(p, "*") {
				return nil, fmt.Errorf("invalid --block-domain wildcard %q: only leading *. subdomain wildcards are supported", raw)
			}
			bp.exact = p
		}

		key := bp.exact + "|" + bp.subSuffix + "|" + bp.bothDomain
		if seen[key] {
			continue
		}
		seen[key] = true
		parsed = append(parsed, bp)
	}

	if len(parsed) == 0 {
		return nil, nil
	}
	return &DomainBlocklist{patterns: parsed}, nil
}

// Match reports whether rawURL resolves to a blocked host. If blocked, it
// returns true along with the matching pattern and normalized host.
func (b *DomainBlocklist) Match(rawURL string) (blocked bool, pattern string, host string) {
	if b == nil || len(b.patterns) == 0 {
		return false, "", ""
	}
	host = extractNormalizedHost(rawURL)
	if host == "" {
		return false, "", ""
	}
	for _, bp := range b.patterns {
		switch {
		case bp.exact != "" && host == bp.exact:
			return true, bp.raw, host
		case bp.subSuffix != "" && strings.HasSuffix(host, bp.subSuffix) && len(host) > len(bp.subSuffix):
			return true, bp.raw, host
		case bp.bothDomain != "" && (host == bp.bothDomain || strings.HasSuffix(host, "."+bp.bothDomain)):
			return true, bp.raw, host
		}
	}
	return false, "", host
}

// Patterns returns the configured raw blocklist patterns.
func (b *DomainBlocklist) Patterns() []string {
	if b == nil || len(b.patterns) == 0 {
		return nil
	}
	out := make([]string, len(b.patterns))
	for i, bp := range b.patterns {
		out[i] = bp.raw
	}
	return out
}

func extractNormalizedHost(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	// Handle schemeless URLs such as "evil.example.com/login".
	if u.Host == "" && u.Scheme == "" {
		if u2, err2 := url.Parse("https://" + s); err2 == nil && u2.Host != "" {
			u = u2
		}
	} else if u.Host == "" && u.Scheme != "" && !strings.Contains(s, "://") {
		// e.g. "evil.example.com:8443/path" gets parsed by url.Parse with Scheme="evil.example.com".
		if u.Scheme != "about" && u.Scheme != "data" && u.Scheme != "javascript" && u.Scheme != "file" {
			if u2, err2 := url.Parse("https://" + s); err2 == nil && u2.Host != "" {
				u = u2
			}
		}
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host
}

// WithDomainBlocklist attaches bl to ctx for executor-side navigation enforcement.
func WithDomainBlocklist(ctx context.Context, bl *DomainBlocklist) context.Context {
	if bl == nil {
		return ctx
	}
	return context.WithValue(ctx, domainBlocklistCtxKey{}, bl)
}

func domainBlocklistFromContext(ctx context.Context) *DomainBlocklist {
	if ctx == nil {
		return nil
	}
	bl, _ := ctx.Value(domainBlocklistCtxKey{}).(*DomainBlocklist)
	return bl
}
