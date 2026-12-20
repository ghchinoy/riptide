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
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

type webMCPCommandOutput struct {
	Diagnostics    *computer.WebMCPDiagnostics     `json:"diagnostics"`
	Tools          []computer.WebMCPTool           `json:"tools"`
	CallResult     *computer.WebMCPExecutionResult `json:"call_result,omitempty"`
	ScreenshotPath string                          `json:"screenshot_path,omitempty"`
}

var webmcpCmd = &cobra.Command{
	GroupID: "agent",
	Use:     "webmcp",
	Short:   "Inspect and invoke WebMCP page tools (no Vertex AI required)",
	Long: `Inspect WebMCP diagnostics (document.modelContext, Permissions-Policy,
CDP Page.getOriginTrials) and enumerate or directly invoke structured page
tools exposed via Chrome's WebMCP Origin Trial.

Works completely standalone without GOOGLE_CLOUD_PROJECT or Vertex AI
credentials. Supports launching a fresh browser (--url) or attaching cleanly
to an already-running Chrome instance (--attach) without closing user tabs.`,
	Example: `  # Inspect a live WebMCP Origin Trial site as JSON
  riptide webmcp --url https://webmcp-live.ghc.wtf/ --json

  # Attach to an open Chrome 159+ tab without closing it on exit
  riptide webmcp --attach http://localhost:9222 --tab-url-match webmcp-live

  # Invoke a WebMCP tool directly and capture a visual verification screenshot
  riptide webmcp --url https://webmcp-live.ghc.wtf/ \
    --call add_text --args '{"text":"Hello WebMCP"}' \
    --screenshot /tmp/after.png --json`,
	RunE: runWebMCP,
}

func init() {
	f := webmcpCmd.Flags()
	f.String("url", "", "URL to navigate to in a fresh Chrome instance")
	f.String("attach", "", "CDP endpoint of an already-running Chrome instance (e.g. http://localhost:9222)")
	f.String("tab-id", "", "Target ID of a specific open tab to attach to (requires --attach)")
	f.String("tab-url-match", "", "Substring match to pick an open tab by URL (requires --attach)")
	f.Bool("show-browser", false, "Show the Chrome window instead of headless mode (with --url)")
	f.String("call", "", "Directly invoke the named WebMCP tool after discovery")
	f.String("args", "{}", "JSON object of arguments for --call")
	f.Bool("allow-consequential", false, "Auto-approve WebMCP tools with annotations.consequentialHint during --call")
	f.Bool("include-debugging", false, "Include annotations.debugging tools in discovery and allow calling them")
	f.String("screenshot", "", "Save a PNG screenshot of the page (after --call when specified)")
	f.Bool("verbose", false, "Print full inputSchema and outputSchema in human-readable output")

	rootCmd.AddCommand(webmcpCmd)
}

func parseWebMCPArgsJSON(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, fmt.Errorf("invalid --args JSON object: %w", err)
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func formatWebMCPAnnotationBadges(a computer.WebMCPAnnotations) string {
	var badges []string
	if a.ReadOnlyHint {
		badges = append(badges, "readOnly")
	}
	if a.ConsequentialHint {
		badges = append(badges, "consequential")
	}
	if a.UntrustedContentHint {
		badges = append(badges, "untrusted")
	}
	if a.Debugging {
		badges = append(badges, "debugging")
	}
	if len(badges) == 0 {
		return "-"
	}
	return strings.Join(badges, ",")
}

func runWebMCP(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	targetURL, _ := flags.GetString("url")
	attachURL, _ := flags.GetString("attach")
	tabID, _ := flags.GetString("tab-id")
	tabURLMatch, _ := flags.GetString("tab-url-match")
	showBrowser, _ := flags.GetBool("show-browser")
	callName, _ := flags.GetString("call")
	argsRaw, _ := flags.GetString("args")
	allowConsequential, _ := flags.GetBool("allow-consequential")
	includeDebugging, _ := flags.GetBool("include-debugging")
	screenshotPath, _ := flags.GetString("screenshot")
	verbose, _ := flags.GetBool("verbose")
	useJSON, _ := cmd.Root().PersistentFlags().GetBool("json")

	if targetURL == "" && attachURL == "" {
		attachURL = viper.GetString("browser.attach_url")
	}
	if targetURL == "" && attachURL == "" {
		return fmt.Errorf("specify either --url <https://...> or --attach <cdp-url>")
	}
	if tabID != "" && tabURLMatch != "" {
		return fmt.Errorf("cannot specify both --tab-id and --tab-url-match; choose one")
	}
	if attachURL == "" && (tabID != "" || tabURLMatch != "") {
		return fmt.Errorf("--tab-id and --tab-url-match require --attach <cdp-url>")
	}

	var callArgs map[string]any
	if callName != "" {
		var err error
		callArgs, err = parseWebMCPArgsJSON(argsRaw)
		if err != nil {
			return err
		}
	}

	ctx, cancel := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var (
		allocCtx    context.Context
		allocCancel context.CancelFunc
		tid         target.ID
		attaching   bool
	)

	if attachURL != "" {
		allocCtx, allocCancel = remote.NewAllocator(ctx, attachURL)
		if tabID != "" || tabURLMatch != "" {
			var err error
			tid, err = computer.ResolveTargetID(allocCtx, tabID, tabURLMatch)
			if err != nil {
				allocCancel()
				return err
			}
			attaching = true
		}
	} else {
		execOpts := append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.WindowSize(1280, 1024),
			chromedp.NoSandbox,
			chromedp.DisableGPU,
		)
		if showBrowser {
			execOpts = append(execOpts, chromedp.Flag("headless", false))
		} else {
			execOpts = append(execOpts, chromedp.Headless)
		}
		allocCtx, allocCancel = chromedp.NewExecAllocator(ctx, execOpts...)
	}
	defer allocCancel()

	var ctxOpts []chromedp.ContextOption
	if tid != "" {
		ctxOpts = append(ctxOpts, chromedp.WithTargetID(tid))
	}
	if attaching {
		ctxOpts = append(ctxOpts, chromedp.WithDetachOnCancel())
	}

	browserCtx, browserCancel := chromedp.NewContext(allocCtx, ctxOpts...)
	defer browserCancel()

	// Initialize the browser on the long-lived browserCtx (NOT a canceled child
	// timeout context) so chromedp binds the browser lifecycle to browserCtx.
	if !attaching {
		if err := chromedp.Do(browserCtx, chromedp.EmulateViewport(1280, 1024)); err != nil {
			return fmt.Errorf("initialize browser viewport: %w", err)
		}
	} else {
		if err := chromedp.Do(browserCtx, chromedp.Func(func(context.Context, *chromedp.Target) error {
			return nil
		})); err != nil {
			return fmt.Errorf("attach to browser target: %w", err)
		}
	}

	if targetURL != "" {
		navCtx, navCancel := context.WithTimeout(browserCtx, 30*time.Second)
		err := chromedp.Do(navCtx,
			chromedp.Navigate(targetURL),
			chromedp.WaitReady(chromedp.CSS("body")),
		)
		navCancel()
		if err != nil {
			return fmt.Errorf("navigate to %q: %w", targetURL, err)
		}
	}

	diag, err := computer.DetectWebMCP(browserCtx)
	if err != nil {
		return err
	}

	allTools, rev, err := computer.DiscoverWebMCPTools(browserCtx)
	if err != nil {
		return err
	}
	diag.Revision = rev
	visibleTools := computer.FilterWebMCPTools(allTools, includeDebugging)

	out := webMCPCommandOutput{
		Diagnostics: diag,
		Tools:       visibleTools,
	}

	if callName != "" {
		var safetyHandler computer.SafetyHandler
		if !useJSON && isTerminal(os.Stdin) {
			safetyHandler = func(explanation string) bool {
				fmt.Fprintf(os.Stderr, "\n%s %s\nProceed? (y/N): ", styleWarn.Render("[SAFETY]"), explanation)
				reader := bufio.NewReader(os.Stdin)
				line, _ := reader.ReadString('\n')
				ans := strings.ToLower(strings.TrimSpace(line))
				return ans == "y" || ans == "yes"
			}
		}

		execRes, execErr := computer.ExecuteWebMCPTool(browserCtx, callName, callArgs, computer.WebMCPExecOptions{
			AllowConsequential: allowConsequential,
			IncludeDebugging:   includeDebugging,
			SafetyHandler:      safetyHandler,
		})
		out.CallResult = execRes
		if execErr != nil {
			if useJSON {
				_ = encodeJSON(cmd, out)
			}
			return execErr
		}
	}

	if screenshotPath != "" {
		shotCtx, shotCancel := context.WithTimeout(browserCtx, 15*time.Second)
		buf, shotErr := chromedp.Run(shotCtx, chromedp.CaptureScreenshot())
		shotCancel()
		if shotErr != nil {
			return fmt.Errorf("capture screenshot: %w", shotErr)
		}
		if err := os.MkdirAll(filepath.Dir(screenshotPath), 0755); err != nil {
			return fmt.Errorf("create screenshot dir: %w", err)
		}
		if err := os.WriteFile(screenshotPath, buf, 0644); err != nil {
			return fmt.Errorf("write screenshot %q: %w", screenshotPath, err)
		}
		out.ScreenshotPath = screenshotPath
	}

	if useJSON {
		return encodeJSON(cmd, out)
	}

	renderWebMCPHumanOutput(cmd, out, verbose)
	return nil
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func encodeJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func renderWebMCPHumanOutput(cmd *cobra.Command, out webMCPCommandOutput, verbose bool) {
	w := cmd.OutOrStdout()
	diag := out.Diagnostics

	surface := string(diag.Surface)
	if surface == "" {
		surface = "absent"
	}

	policyStr := "unavailable"
	if diag.PermissionsPolicy.Checked && diag.PermissionsPolicy.Allowed != nil {
		if *diag.PermissionsPolicy.Allowed {
			policyStr = fmt.Sprintf("allowed (%s)", diag.PermissionsPolicy.Source)
		} else {
			policyStr = fmt.Sprintf("blocked (%s)", diag.PermissionsPolicy.Source)
		}
	}

	otStr := "not found"
	if diag.OriginTrial.Error != "" {
		otStr = "unavailable (" + diag.OriginTrial.Error + ")"
	} else if diag.OriginTrial.Found {
		otStr = fmt.Sprintf("%s (%s, %d token(s))", diag.OriginTrial.TrialName, diag.OriginTrial.Status, len(diag.OriginTrial.Tokens))
	}

	_, _ = fmt.Fprintf(w, "WebMCP Diagnostics\n%s\n", separator(50))
	_, _ = fmt.Fprintf(w, "  URL:                %s\n", diag.URL)
	_, _ = fmt.Fprintf(w, "  ModelContext:       %s\n", surface)
	_, _ = fmt.Fprintf(w, "  Permissions-Policy: %s\n", policyStr)
	_, _ = fmt.Fprintf(w, "  Origin Trial:       %s\n", otStr)
	_, _ = fmt.Fprintf(w, "  Tools Discovered:   %d (revision=%d)\n\n", len(out.Tools), diag.Revision)

	if len(out.Tools) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "NAME\tTITLE\tANNOTATIONS\tDESCRIPTION")
		for _, t := range out.Tools {
			desc := t.Description
			if !verbose && len(desc) > 56 {
				desc = desc[:53] + "..."
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n",
				t.Name, t.Title, formatWebMCPAnnotationBadges(t.Annotations), desc)
		}
		_ = tw.Flush()

		if verbose {
			_, _ = fmt.Fprintln(w, "\nTool Schemas:")
			for _, t := range out.Tools {
				inBytes, _ := json.Marshal(t.InputSchema)
				outBytes, _ := json.Marshal(t.OutputSchema)
				_, _ = fmt.Fprintf(w, "  - %s\n      inputSchema:  %s\n      outputSchema: %s\n", t.Name, string(inBytes), string(outBytes))
			}
		}
	}

	if out.CallResult != nil {
		resBytes, _ := json.MarshalIndent(out.CallResult.Result, "  ", "  ")
		_, _ = fmt.Fprintf(w, "\nTool Call Result (%s):\n  %s\n", out.CallResult.ToolName, string(resBytes))
		if out.CallResult.UntrustedContent {
			_, _ = fmt.Fprintf(w, "  [warning: annotations.untrustedContentHint=true]\n")
		}
		if out.CallResult.DialogOpened {
			_, _ = fmt.Fprintf(w, "  [notice: tool opened a modal <dialog>]\n")
		}
	}
	if out.ScreenshotPath != "" {
		_, _ = fmt.Fprintf(w, "\nScreenshot saved: %s\n", out.ScreenshotPath)
	}
}
