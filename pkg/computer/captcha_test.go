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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/chromedp/chromedp"
)

func TestEvaluateCaptchaSignals(t *testing.T) {
	cases := []struct {
		name     string
		signals  captchaDOMSignals
		detected bool
		kind     string
	}{
		{
			name:     "clean_page",
			signals:  captchaDOMSignals{BodySample: "Welcome to our normal app"},
			detected: false,
		},
		{
			name:     "recaptcha_iframe",
			signals:  captchaDOMSignals{IframeSrcs: []string{"https://www.google.com/recaptcha/api2/anchor?k=abc"}},
			detected: true,
			kind:     "recaptcha_iframe",
		},
		{
			name:     "hcaptcha_iframe",
			signals:  captchaDOMSignals{IframeSrcs: []string{"https://newassets.hcaptcha.com/captcha/v1/anchor"}},
			detected: true,
			kind:     "hcaptcha_iframe",
		},
		{
			name:     "turnstile_iframe",
			signals:  captchaDOMSignals{IframeSrcs: []string{"https://challenges.cloudflare.com/cdn-cgi/challenge-platform"}},
			detected: true,
			kind:     "turnstile_iframe",
		},
		{
			name:     "unusual_traffic_text",
			signals:  captchaDOMSignals{BodySample: "Our systems have detected unusual traffic from your computer network."},
			detected: true,
			kind:     "unusual_traffic",
		},
		{
			name:     "robot_checkbox",
			signals:  captchaDOMSignals{RobotLabel: "I am not a robot"},
			detected: true,
			kind:     "robot_checkbox",
		},
		{
			name:     "sitekey_widget",
			signals:  captchaDOMSignals{HasSiteKey: true},
			detected: true,
			kind:     "captcha_sitekey",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateCaptchaSignals(tc.signals)
			if got.Detected != tc.detected || (tc.detected && got.Kind != tc.kind) {
				t.Errorf("evaluateCaptchaSignals() = %+v, want detected=%v kind=%q", got, tc.detected, tc.kind)
			}
		})
	}
}

func TestDetectCaptcha_ChromeIntegration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/clean":
			_, _ = fmt.Fprint(w, `<html><body><h1>Clean Page</h1><button>Submit</button></body></html>`)
		case "/unusual":
			_, _ = fmt.Fprint(w, `<html><body><h1>Sorry</h1><p>Our systems have detected unusual traffic from your computer network.</p></body></html>`)
		case "/checkbox":
			_, _ = fmt.Fprint(w, `<html><body><div class="g-recaptcha" data-sitekey="test-key"><label><input type="checkbox"> I am not a robot</label></div></body></html>`)
		}
	}))
	defer srv.Close()

	allocOpts := managedChromeExecAllocatorOptions("RiptideCaptchaTest", false)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), allocOpts...)
	defer cancelAlloc()

	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	if err := chromedp.Do(browserCtx, chromedp.Navigate(srv.URL+"/clean")); err != nil {
		t.Fatalf("navigate /clean failed: %v", err)
	}
	det, err := DetectCaptcha(browserCtx)
	if err != nil {
		t.Fatalf("DetectCaptcha(/clean) error: %v", err)
	}
	if det.Detected {
		t.Errorf("DetectCaptcha(/clean) = %+v, want false", det)
	}

	if err := chromedp.Do(browserCtx, chromedp.Navigate(srv.URL+"/unusual")); err != nil {
		t.Fatalf("navigate /unusual failed: %v", err)
	}
	det, err = DetectCaptcha(browserCtx)
	if err != nil {
		t.Fatalf("DetectCaptcha(/unusual) error: %v", err)
	}
	if !det.Detected || det.Kind != "unusual_traffic" {
		t.Errorf("DetectCaptcha(/unusual) = %+v, want unusual_traffic", det)
	}

	if err := chromedp.Do(browserCtx, chromedp.Navigate(srv.URL+"/checkbox")); err != nil {
		t.Fatalf("navigate /checkbox failed: %v", err)
	}
	det, err = DetectCaptcha(browserCtx)
	if err != nil {
		t.Fatalf("DetectCaptcha(/checkbox) error: %v", err)
	}
	if !det.Detected || det.Kind != "recaptcha_widget" {
		t.Errorf("DetectCaptcha(/checkbox) = %+v, want recaptcha_widget", det)
	}
}
