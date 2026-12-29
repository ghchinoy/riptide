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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

func TestDomainBlocklist_Match(t *testing.T) {
	bl, err := NewDomainBlocklist([]string{
		"evil.example.com",
		"*.ads.example.com",
		".tracker.example.org",
	})
	if err != nil {
		t.Fatalf("NewDomainBlocklist failed: %v", err)
	}

	cases := []struct {
		url     string
		blocked bool
		pattern string
	}{
		{"https://evil.example.com/phish", true, "evil.example.com"},
		{"http://EVIL.EXAMPLE.COM:8080/login", true, "evil.example.com"},
		{"evil.example.com/path", true, "evil.example.com"},
		{"evil.example.com:8443/path", true, "evil.example.com"},
		{"https://sub.evil.example.com/", false, ""},
		{"https://notevil.example.com/", false, ""},
		{"https://pixel.ads.example.com/img.png", true, "*.ads.example.com"},
		{"https://a.b.ads.example.com/", true, "*.ads.example.com"},
		{"https://ads.example.com/", false, ""},
		{"https://badads.example.com/", false, ""},
		{"https://tracker.example.org/", true, ".tracker.example.org"},
		{"https://eu.tracker.example.org/collect", true, ".tracker.example.org"},
		{"https://safe.example.com/", false, ""},
		{"about:blank", false, ""},
	}

	for _, tc := range cases {
		blocked, pat, _ := bl.Match(tc.url)
		if blocked != tc.blocked || pat != tc.pattern {
			t.Errorf("Match(%q) = (%v, %q), want (%v, %q)", tc.url, blocked, pat, tc.blocked, tc.pattern)
		}
	}
}

func TestNewDomainBlocklist_Validation(t *testing.T) {
	bl, err := NewDomainBlocklist(nil)
	if err != nil || bl != nil {
		t.Fatalf("NewDomainBlocklist(nil) = (%v, %v), want (nil, nil)", bl, err)
	}
	if blocked, _, _ := bl.Match("https://evil.example.com"); blocked {
		t.Error("nil blocklist should not block anything")
	}

	invalid := []string{
		"",
		"   ",
		"*. ",
		"*.*.example.com",
		"bad.*.example.com",
		"evil.example.com/path",
		".",
	}
	for _, pat := range invalid {
		if _, err := NewDomainBlocklist([]string{pat}); err == nil {
			t.Errorf("NewDomainBlocklist(%q) succeeded, want error", pat)
		}
	}
}

func TestExecute_DomainBlocklistInterception(t *testing.T) {
	if testing.Short() {
		// Still run — matches executor_test.go / secrets_test.go offline Chrome pattern.
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<html><body><h1>Page %s</h1></body></html>", r.URL.Path)
	}))
	defer srv.Close()

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WindowSize(1280, 1024),
		chromedp.NoSandbox,
		chromedp.DisableGPU,
		chromedp.Headless,
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()

	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	// Initialize the target on the long-lived browserCtx first (never on a
	// short-lived child timeout context, which tears down the target on cancel).
	if err := chromedp.Do(browserCtx, chromedp.Navigate(srv.URL+"/allowed")); err != nil {
		t.Fatalf("initial navigate failed: %v", err)
	}

	t.Run("blocks_navigate_to_matching_domain", func(t *testing.T) {
		bl, err := NewDomainBlocklist([]string{"evil.example.com", "*.ads.example.com"})
		if err != nil {
			t.Fatalf("NewDomainBlocklist failed: %v", err)
		}
		ctx := WithDomainBlocklist(browserCtx, bl)

		res, err := Execute(ctx, &genai.FunctionCall{
			Name: "navigate",
			Args: map[string]any{"url": "https://sub.ads.example.com/tracker"},
		}, 1280, 1024)
		if err == nil {
			t.Fatal("expected blocked navigation error, got nil")
		}
		var blockedErr *DomainBlockedError
		if !errors.As(err, &blockedErr) {
			t.Fatalf("expected *DomainBlockedError, got %T: %v", err, err)
		}
		if blockedErr.Host != "sub.ads.example.com" || blockedErr.Pattern != "*.ads.example.com" {
			t.Errorf("unexpected DomainBlockedError: %+v", blockedErr)
		}
		if res["blocked"] != true {
			t.Errorf("res[blocked] = %v, want true", res["blocked"])
		}
		if gotURL, _ := res["url"].(string); !strings.HasSuffix(gotURL, "/allowed") {
			t.Errorf("browser navigated away despite block; current url = %q", gotURL)
		}
	})

	t.Run("blocks_go_forward_to_blocked_history_entry", func(t *testing.T) {
		// Navigate to /second on 127.0.0.1, then go back to /allowed so /second is
		// in the forward history stack. Then attach a blocklist for 127.0.0.1 and
		// verify go_forward is intercepted before moving forward.
		stepCtx, stepCancel := context.WithTimeout(browserCtx, 15*time.Second)
		defer stepCancel()
		if err := chromedp.Do(stepCtx, chromedp.Navigate(srv.URL+"/second")); err != nil {
			t.Fatalf("navigate /second failed: %v", err)
		}
		if _, err := chromedp.Run(stepCtx, chromedp.Evaluate[any]("window.history.back()")); err != nil {
			t.Fatalf("history.back failed: %v", err)
		}
		// Wait briefly for bfcache/history transition back to /allowed.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if loc, err := chromedp.Run(stepCtx, chromedp.Evaluate[string]("window.location.pathname")); err == nil && loc == "/allowed" {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		bl, err := NewDomainBlocklist([]string{"127.0.0.1"})
		if err != nil {
			t.Fatalf("NewDomainBlocklist failed: %v", err)
		}
		ctx := WithDomainBlocklist(browserCtx, bl)

		res, err := Execute(ctx, &genai.FunctionCall{
			Name: "go_forward",
			Args: map[string]any{},
		}, 1280, 1024)
		if err == nil {
			t.Fatal("expected blocked go_forward error, got nil")
		}
		var blockedErr *DomainBlockedError
		if !errors.As(err, &blockedErr) {
			t.Fatalf("expected *DomainBlockedError, got %T: %v", err, err)
		}
		if blockedErr.Action != "go_forward" || blockedErr.Host != "127.0.0.1" {
			t.Errorf("unexpected DomainBlockedError: %+v", blockedErr)
		}
		if gotURL, _ := res["url"].(string); !strings.HasSuffix(gotURL, "/allowed") {
			t.Errorf("go_forward moved despite block; current url = %q", gotURL)
		}
	})
}
