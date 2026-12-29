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
	"strings"
	"time"

	"github.com/chromedp/chromedp"
)

// CaptchaDetection reports whether a CAPTCHA or anti-bot verification barrier
// was programmatically detected in the current page DOM.
type CaptchaDetection struct {
	Detected bool   `json:"detected"`
	Kind     string `json:"kind,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type captchaDOMSignals struct {
	IframeSrcs   []string `json:"iframe_srcs"`
	IframeTitles []string `json:"iframe_titles"`
	HasRecaptcha bool     `json:"has_recaptcha"`
	HasHCaptcha  bool     `json:"has_hcaptcha"`
	HasTurnstile bool     `json:"has_turnstile"`
	HasSiteKey   bool     `json:"has_site_key"`
	RobotLabel   string   `json:"robot_label"`
	BodySample   string   `json:"body_sample"`
}

const captchaProbeJS = `(() => {
  const iframes = Array.from(document.querySelectorAll('iframe'));
  const iframeSrcs = iframes.map(f => (f.getAttribute('src') || '').toLowerCase()).filter(Boolean).slice(0, 20);
  const iframeTitles = iframes.map(f => (f.getAttribute('title') || '').toLowerCase()).filter(Boolean).slice(0, 20);
  const hasRecaptcha = !!document.querySelector('.g-recaptcha, #recaptcha, [class*="g-recaptcha"]');
  const hasHCaptcha = !!document.querySelector('.h-captcha, [class*="h-captcha"]');
  const hasTurnstile = !!document.querySelector('.cf-turnstile, [class*="cf-turnstile"]');
  const hasSiteKey = !!document.querySelector('[data-sitekey]');
  let robotLabel = '';
  const labels = Array.from(document.querySelectorAll('label, [role="checkbox"], span, div'));
  for (const el of labels) {
    const txt = (el.textContent || '').trim();
    if (txt.length > 0 && txt.length <= 60 && /i(?:'m| am) not a robot/i.test(txt)) {
      if (el.querySelector('input[type="checkbox"]') || el.closest('label') || document.querySelector('input[type="checkbox"]')) {
        robotLabel = txt;
        break;
      }
    }
  }
  const bodySample = document.body && document.body.innerText ? document.body.innerText.slice(0, 4000) : '';
  return {
    iframe_srcs: iframeSrcs,
    iframe_titles: iframeTitles,
    has_recaptcha: hasRecaptcha,
    has_hcaptcha: hasHCaptcha,
    has_turnstile: hasTurnstile,
    has_site_key: hasSiteKey,
    robot_label: robotLabel,
    body_sample: bodySample,
  };
})()`

var captchaTextIndicators = []struct {
	needle string
	kind   string
}{
	{"our systems have detected unusual traffic", "unusual_traffic"},
	{"verify you are human", "human_verification"},
	{"complete the security check", "security_check"},
	{"confirm you are not a robot", "robot_challenge"},
}

// evaluateCaptchaSignals classifies raw DOM signals into a CaptchaDetection.
func evaluateCaptchaSignals(s captchaDOMSignals) CaptchaDetection {
	for _, src := range s.IframeSrcs {
		switch {
		case strings.Contains(src, "recaptcha"):
			return CaptchaDetection{Detected: true, Kind: "recaptcha_iframe", Detail: fmt.Sprintf("iframe src matched recaptcha (%s)", truncateText(src, 120))}
		case strings.Contains(src, "hcaptcha.com"):
			return CaptchaDetection{Detected: true, Kind: "hcaptcha_iframe", Detail: fmt.Sprintf("iframe src matched hcaptcha (%s)", truncateText(src, 120))}
		case strings.Contains(src, "challenges.cloudflare.com"):
			return CaptchaDetection{Detected: true, Kind: "turnstile_iframe", Detail: fmt.Sprintf("iframe src matched Cloudflare Turnstile (%s)", truncateText(src, 120))}
		}
	}
	for _, title := range s.IframeTitles {
		switch {
		case strings.Contains(title, "recaptcha"):
			return CaptchaDetection{Detected: true, Kind: "recaptcha_iframe", Detail: fmt.Sprintf("iframe title matched reCAPTCHA (%q)", title)}
		case strings.Contains(title, "hcaptcha"):
			return CaptchaDetection{Detected: true, Kind: "hcaptcha_iframe", Detail: fmt.Sprintf("iframe title matched hCaptcha (%q)", title)}
		}
	}
	if s.HasRecaptcha {
		return CaptchaDetection{Detected: true, Kind: "recaptcha_widget", Detail: "DOM contains .g-recaptcha / #recaptcha widget"}
	}
	if s.HasHCaptcha {
		return CaptchaDetection{Detected: true, Kind: "hcaptcha_widget", Detail: "DOM contains .h-captcha widget"}
	}
	if s.HasTurnstile {
		return CaptchaDetection{Detected: true, Kind: "turnstile_widget", Detail: "DOM contains .cf-turnstile widget"}
	}
	if s.HasSiteKey {
		return CaptchaDetection{Detected: true, Kind: "captcha_sitekey", Detail: "DOM contains [data-sitekey] challenge attribute"}
	}
	if s.RobotLabel != "" {
		return CaptchaDetection{Detected: true, Kind: "robot_checkbox", Detail: fmt.Sprintf("DOM contains CAPTCHA-style checkbox label %q", s.RobotLabel)}
	}
	lowerBody := strings.ToLower(s.BodySample)
	for _, ind := range captchaTextIndicators {
		if strings.Contains(lowerBody, ind.needle) {
			return CaptchaDetection{Detected: true, Kind: ind.kind, Detail: fmt.Sprintf("page text contains %q", ind.needle)}
		}
	}
	return CaptchaDetection{}
}

// DetectCaptcha probes the active Chrome page DOM for CAPTCHA widgets,
// challenge iframes, and anti-bot interstitials using a bounded child context.
func DetectCaptcha(ctx context.Context) (CaptchaDetection, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	signals, err := chromedp.Run(probeCtx, chromedp.Evaluate[captchaDOMSignals](captchaProbeJS))
	if err != nil {
		return CaptchaDetection{}, err
	}
	return evaluateCaptchaSignals(signals), nil
}
