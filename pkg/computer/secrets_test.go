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
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

func TestSecretStore_ValidationAndResolution(t *testing.T) {
	if s, err := NewSecretStore(nil); err != nil || s != nil {
		t.Fatalf("NewSecretStore(nil) = (%v, %v), want (nil, nil)", s, err)
	}
	if _, err := NewSecretStore(map[string]string{"1BAD": "val"}); err == nil {
		t.Error("NewSecretStore(invalid name) = nil error, want error")
	}
	if _, err := NewSecretStore(map[string]string{"API_KEY": ""}); err == nil {
		t.Error("NewSecretStore(empty value) = nil error, want error")
	}

	store, err := NewSecretStore(map[string]string{
		"API_KEY":  "sk-live-secret+123",
		"SHORT":    "sk-live",
		"PASSWORD": "p@ss/word",
	})
	if err != nil {
		t.Fatalf("NewSecretStore valid map failed: %v", err)
	}

	// Deep resolution must not mutate the original args map.
	origArgs := map[string]any{
		"text": "Bearer {{secret:API_KEY}}",
		"nested": map[string]any{
			"pw": "{{secret:PASSWORD}}",
		},
		"list": []any{"{{secret:SHORT}}", 42},
	}
	resolved, used, err := store.ResolveArgs(origArgs)
	if err != nil {
		t.Fatalf("ResolveArgs failed: %v", err)
	}
	if resolved["text"] != "Bearer sk-live-secret+123" {
		t.Errorf("resolved[text] = %q, want %q", resolved["text"], "Bearer sk-live-secret+123")
	}
	if origArgs["text"] != "Bearer {{secret:API_KEY}}" {
		t.Errorf("origArgs[text] was mutated to %q", origArgs["text"])
	}
	if len(used) != 3 {
		t.Errorf("len(used) = %d (%v), want 3", len(used), used)
	}

	// Unknown placeholder returns descriptive error.
	if _, _, err := store.ResolveString("use {{secret:UNKNOWN_KEY}}"); err == nil || !strings.Contains(err.Error(), "UNKNOWN_KEY") {
		t.Errorf("ResolveString(unknown) err = %v, want error naming UNKNOWN_KEY", err)
	}

	// Longest-first redaction + URL-escaped variant + writer contract.
	rawLine := "key=sk-live-secret+123 escaped=" + url.QueryEscape("sk-live-secret+123") + " short=sk-live"
	got := store.RedactString(rawLine)
	if strings.Contains(got, "sk-live") {
		t.Errorf("RedactString leaked secret: %q", got)
	}
	if !strings.Contains(got, "[REDACTED:API_KEY]") || !strings.Contains(got, "[REDACTED:SHORT]") {
		t.Errorf("RedactString = %q, want [REDACTED:API_KEY] and [REDACTED:SHORT]", got)
	}

	var buf bytes.Buffer
	rw := store.RedactingWriter(&buf)
	n, err := rw.Write([]byte("Typing: sk-live-secret+123\n"))
	if err != nil || n != len("Typing: sk-live-secret+123\n") {
		t.Fatalf("RedactingWriter.Write = (%d, %v), want (%d, nil)", n, err, len("Typing: sk-live-secret+123\n"))
	}
	if strings.Contains(buf.String(), "sk-live-secret+123") || !strings.Contains(buf.String(), "[REDACTED:API_KEY]") {
		t.Errorf("RedactingWriter output = %q, want redacted value", buf.String())
	}

	redErr := store.RedactError(errors.New("failed with p@ss/word"))
	if strings.Contains(redErr.Error(), "p@ss/word") || !strings.Contains(redErr.Error(), "[REDACTED:PASSWORD]") {
		t.Errorf("RedactError = %q, want redacted error", redErr.Error())
	}

	// System instruction announces placeholder names, never raw values.
	si := buildSystemInstructionWithSecrets(store)
	siText := si.Parts[0].Text
	if !strings.Contains(siText, "{{secret:API_KEY}}") {
		t.Errorf("system instruction missing {{secret:API_KEY}}")
	}
	if strings.Contains(siText, "sk-live-secret+123") {
		t.Errorf("system instruction leaked raw secret value")
	}
}

func TestExecute_SecretPlaceholderInjectionAndRedaction(t *testing.T) {
	const rawSecret = "AQ.TestSecretKey_987654321"

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!DOCTYPE html>
<html><body>
<secret-host></secret-host>
<script>
window.__typedSecret = "";
class SecretHost extends HTMLElement {
	constructor() {
		super();
		const sr = this.attachShadow({ mode: "open" });
		const inp = document.createElement("input");
		inp.type = "password";
		inp.style.cssText = "position:fixed;top:20px;left:20px;width:240px;height:40px;";
		inp.addEventListener("input", () => {
			window.__typedSecret = inp.value;
			// Simulate a page echoing a secret into the URL query string.
			history.replaceState(null, "", "/?leaked=" + encodeURIComponent(inp.value));
		});
		sr.appendChild(inp);
	}
}
customElements.define("secret-host", SecretHost);
</script>
</body></html>`)
	}))
	defer ts.Close()

	store, err := NewSecretStore(map[string]string{"GEMINI_API_KEY": rawSecret})
	if err != nil {
		t.Fatalf("NewSecretStore failed: %v", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.WindowSize(1280, 1024), chromedp.NoSandbox)
	allocCtx, allocCancel := chromedp.NewExecAllocator(t.Context(), opts...)
	defer allocCancel()

	browserCtx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()
	ctx := WithSecretStore(browserCtx, store)

	if err := chromedp.Do(ctx,
		chromedp.EmulateViewport(1280, 1024),
		chromedp.Navigate(ts.URL),
		chromedp.WaitReady(chromedp.CSS("secret-host")),
	); err != nil {
		t.Fatalf("navigate secret fixture failed: %v", err)
	}

	// Click the Shadow DOM input.
	if _, err := Execute(ctx, &genai.FunctionCall{
		Name: "click",
		Args: map[string]any{"x": 78.0, "y": 39.0},
	}, 1280, 1024); err != nil {
		t.Fatalf("click secret input failed: %v", err)
	}

	// Type using placeholder — Execute resolves at dispatch time and redacts outputs.
	typeCall := &genai.FunctionCall{
		Name: "type",
		Args: map[string]any{"text": "{{secret:GEMINI_API_KEY}}"},
	}
	res, err := Execute(ctx, typeCall, 1280, 1024)
	if err != nil {
		t.Fatalf("Execute(type placeholder) failed: %v", err)
	}

	// 1. Original FunctionCall args MUST retain only the placeholder (never raw secret).
	if typeCall.Args["text"] != "{{secret:GEMINI_API_KEY}}" {
		t.Errorf("typeCall.Args[text] = %q, want placeholder preserved", typeCall.Args["text"])
	}

	// 2. Browser input actually received the real secret value.
	gotDOM, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__typedSecret`))
	if err != nil {
		t.Fatalf("Evaluate(window.__typedSecret) failed: %v", err)
	}
	if gotDOM != rawSecret {
		t.Errorf("browser shadow input received %q, want %q", gotDOM, rawSecret)
	}

	// 3. Returned URL echoed in res["url"] MUST be redacted before entering model history.
	resURL, _ := res["url"].(string)
	if strings.Contains(resURL, rawSecret) || strings.Contains(resURL, url.QueryEscape(rawSecret)) {
		t.Errorf("Execute returned unredacted URL: %q", resURL)
	}
	if !strings.Contains(resURL, "[REDACTED:GEMINI_API_KEY]") {
		t.Errorf("Execute returned URL = %q, want [REDACTED:GEMINI_API_KEY]", resURL)
	}
}
