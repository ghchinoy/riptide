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
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/ghchinoy/riptide/pkg/computer"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var targetsCmd = &cobra.Command{
	GroupID: "agent",
	Use:     "targets",
	Short:   "List open windows/tabs from an existing Chrome instance",
	Long: `Targets queries a running Chrome instance (started with --remote-debugging-port)
and displays a list of open targets (tabs, windows, service workers).

Pass the resulting Target ID to 'riptide run --attach <url> --tab-id <id>' or use a
URL substring with 'riptide run --attach <url> --tab-url-match <substring>'.`,
	Example: `  # List open tabs from Chrome running at default debugging port
  riptide targets --cdp-url http://localhost:9222

  # Show all target types including background pages / service workers
  riptide targets --cdp-url http://localhost:9222 --all

  # Probe open tabs for WebMCP tool counts and Origin Trial status
  riptide targets --cdp-url http://localhost:9222 --webmcp`,
	RunE: runTargets,
}

func init() {
	f := targetsCmd.Flags()
	f.String("cdp-url", "", "CDP HTTP or WebSocket URL of the Chrome instance (default: config/browser.attach_url or http://127.0.0.1:9222)")
	f.Bool("all", false, "Show all target types (default shows only 'page' targets / tabs)")
	f.Bool("webmcp", false, "Probe open page targets for WebMCP availability and tool count (cleanly detaches without closing tabs)")

	rootCmd.AddCommand(targetsCmd)
}

type targetRow struct {
	TargetID      string `json:"target_id"`
	Type          string `json:"type"`
	Attached      bool   `json:"attached"`
	Title         string `json:"title"`
	URL           string `json:"url"`
	WebMCPChecked bool   `json:"webmcp_checked,omitempty"`
	WebMCPTools   int    `json:"webmcp_tools,omitempty"`
	WebMCPSurface string `json:"webmcp_surface,omitempty"`
	WebMCPStatus  string `json:"webmcp_status,omitempty"`
}

func runTargets(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	cdpURL, _ := flags.GetString("cdp-url")
	if cdpURL == "" {
		cdpURL = viper.GetString("browser.attach_url")
	}
	if cdpURL == "" {
		cdpURL = "http://127.0.0.1:9222"
	}
	showAll, _ := flags.GetBool("all")
	probeWebMCP, _ := flags.GetBool("webmcp")
	useJSON, _ := cmd.Root().PersistentFlags().GetBool("json")

	timeout := 10 * time.Second
	if probeWebMCP {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(commandContext(cmd), timeout)
	defer cancel()

	allocCtx, allocCancel := remote.NewAllocator(ctx, cdpURL)
	defer allocCancel()

	targetCtx, targetCancel := chromedp.NewContext(allocCtx)
	defer targetCancel()

	targets, err := chromedp.Targets(targetCtx)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "connection refused") || strings.Contains(msg, "dial tcp") || strings.Contains(msg, "no such host") || strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "EOF") {
			return fmt.Errorf("could not connect to Chrome DevTools Protocol at %s (%v)\nEnsure Chrome was launched with '--remote-debugging-port' (see README for launch commands)", cdpURL, err)
		}
		return fmt.Errorf("failed to query CDP targets at %s: %w", cdpURL, err)
	}

	var rows []targetRow
	for _, t := range targets {
		if !showAll && t.Type != "page" {
			continue
		}
		row := targetRow{
			TargetID: string(t.TargetID),
			Type:     t.Type,
			Attached: t.Attached,
			Title:    t.Title,
			URL:      t.URL,
		}
		if probeWebMCP && t.Type == "page" {
			row.WebMCPChecked = true
			row.WebMCPStatus = "-"
			tabCtx, tabCancel := chromedp.NewContext(allocCtx, chromedp.WithTargetID(t.TargetID), chromedp.WithDetachOnCancel())
			diag, dErr := computer.DetectWebMCP(tabCtx)
			if dErr == nil && diag != nil && diag.Available {
				tools, _, _ := computer.DiscoverWebMCPTools(tabCtx)
				row.WebMCPTools = len(tools)
				row.WebMCPSurface = string(diag.Surface)
				if diag.OriginTrial.Enabled {
					row.WebMCPStatus = fmt.Sprintf("%d tools (OT:Enabled)", len(tools))
				} else {
					row.WebMCPStatus = fmt.Sprintf("%d tools", len(tools))
				}
			}
			tabCancel()
		}
		rows = append(rows, row)
	}

	if useJSON {
		if rows == nil {
			rows = []targetRow{}
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}

	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	if probeWebMCP {
		_, _ = fmt.Fprintln(w, "TARGET ID\tTYPE\tATTACHED\tWEBMCP\tTITLE\tURL")
	} else {
		_, _ = fmt.Fprintln(w, "TARGET ID\tTYPE\tATTACHED\tTITLE\tURL")
	}

	for _, r := range rows {
		attached := "no"
		if r.Attached {
			attached = "yes"
		}
		title := r.Title
		if len(title) > 40 {
			title = title[:37] + "..."
		}
		urlStr := r.URL
		if len(urlStr) > 60 {
			urlStr = urlStr[:57] + "..."
		}
		if probeWebMCP {
			badge := r.WebMCPStatus
			if badge == "" {
				badge = "-"
			}
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.TargetID, r.Type, attached, badge, title, urlStr)
		} else {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.TargetID, r.Type, attached, title, urlStr)
		}
	}
	_ = w.Flush()

	if len(rows) == 0 {
		if !showAll {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "\nNo open page targets found. Use --all to show non-page targets.")
		} else {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "\nNo targets found.")
		}
	}
	return nil
}
