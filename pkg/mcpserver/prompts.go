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

package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (s *Server) registerPrompts() {
	s.mcp.AddPrompt(&mcp.Prompt{
		Name:        "audit-page",
		Title:       "Audit Web Page",
		Description: "Guides a structured visual, accessibility tree (AXT), contrast, and layout overflow audit of a URL via Riptide Mode A or Mode B tools.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "url",
				Description: "Target page URL to audit (e.g. https://example.com)",
				Required:    true,
			},
			{
				Name:        "focus",
				Description: "Optional audit focus area (e.g. contrast, keyboard, overflow, shadow-dom, forms)",
				Required:    false,
			},
		},
	}, s.handleAuditPagePrompt)

	s.mcp.AddPrompt(&mcp.Prompt{
		Name:        "inspect-webmcp",
		Title:       "Inspect WebMCP Tools",
		Description: "Inspects WebMCP diagnostics and enumerates registered page tools, categorizing safe read-only tools vs consequential tools.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "url",
				Description: "Target URL to open in a fresh headless Chrome tab (mutually exclusive with attach_url)",
				Required:    false,
			},
			{
				Name:        "attach_url",
				Description: "CDP endpoint of an already-running Chrome instance (e.g. http://localhost:9222)",
				Required:    false,
			},
		},
	}, s.handleInspectWebMCPPrompt)

	s.mcp.AddPrompt(&mcp.Prompt{
		Name:        "run-gherkin",
		Title:       "Run Gherkin Behavioral Scenario",
		Description: "Executes a Gherkin .feature scenario or suite through Riptide with 3-layer verification and triages Layer 1 invariants, Layer 2 traces, and Layer 3 Then verdicts.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "feature",
				Description: "Absolute path to a Gherkin .feature file or suite.json manifest",
				Required:    true,
			},
			{
				Name:        "tags",
				Description: "Optional Cucumber tag expression filter (e.g. '@offline-capable' or 'not @live-api')",
				Required:    false,
			},
		},
	}, s.handleRunGherkinPrompt)
}

func (s *Server) handleAuditPagePrompt(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	url := strings.TrimSpace(req.Params.Arguments["url"])
	if url == "" {
		return nil, fmt.Errorf("url argument is required")
	}
	focus := strings.TrimSpace(req.Params.Arguments["focus"])

	focusLine := "Evaluate visual hierarchy, layout overflow/clipping, color contrast, interactive target sizing, and accessibility tree (AXT) labeling."
	if focus != "" {
		focusLine = fmt.Sprintf("Prioritize auditing %q in addition to general visual hierarchy, layout overflow, contrast, and AXT labeling.", focus)
	}

	text := fmt.Sprintf(`Audit the web page at %s using Riptide MCP tools:

1. Open the page with browser_open (url=%q) and capture the initial screenshot and accessibility metadata.
2. Call browser_act with action="get_page_layout" (which pierces open Shadow DOM trees) to map all interactive controls, bounds, and ARIA roles.
3. For any suspicious spacing, colors, contrast, or clipped containers, verify exact computed CSS values with browser_act action="get_computed_style".
4. %s
5. Always call browser_close when finished, and summarize findings by severity with concrete element selectors, coordinates, and remediation guidance.`, url, url, focusLine)

	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("Visual and accessibility audit workflow for %s", url),
		Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: text},
		}},
	}, nil
}

func (s *Server) handleInspectWebMCPPrompt(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	targetURL := strings.TrimSpace(req.Params.Arguments["url"])
	attachURL := strings.TrimSpace(req.Params.Arguments["attach_url"])
	if (targetURL == "" && attachURL == "") || (targetURL != "" && attachURL != "") {
		return nil, fmt.Errorf("provide exactly one of url or attach_url")
	}

	targetDesc := fmt.Sprintf("url=%q", targetURL)
	if attachURL != "" {
		targetDesc = fmt.Sprintf("attach_url=%q", attachURL)
	}

	text := fmt.Sprintf(`Inspect WebMCP support and registered page tools for %s:

1. Call riptide_webmcp_list with %s (zero Vertex AI cost).
2. Report diagnostics: availability, API surface (document.modelContext vs navigator.modelContext), Origin Trial status, and Permissions-Policy flags.
3. Group discovered tools into:
   - Safe / read-only tools (annotations.readOnlyHint == true)
   - Mutating / consequential tools (annotations.consequentialHint == true — fail closed unless explicitly approved)
   - Untrusted output tools (annotations.untrustedContentHint == true)
4. Recommend safe read-only verification calls first before requesting user confirmation for any consequential tool.`, targetDesc, targetDesc)

	return &mcp.GetPromptResult{
		Description: "WebMCP diagnostics and tool safety classification workflow",
		Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: text},
		}},
	}, nil
}

func (s *Server) handleRunGherkinPrompt(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	feature := strings.TrimSpace(req.Params.Arguments["feature"])
	if feature == "" {
		return nil, fmt.Errorf("feature argument is required")
	}
	tags := strings.TrimSpace(req.Params.Arguments["tags"])

	tagClause := ""
	if tags != "" {
		tagClause = fmt.Sprintf(" with tags=%q", tags)
	}

	text := fmt.Sprintf(`Execute and triage the Gherkin behavioral specification at %s%s:

1. If running a single scenario, call riptide_run (feature=%q%s, invariants=true, verify=true; add async=true if the scenario may exceed 15 turns). For multi-scenario manifests or directories, call riptide_test (target=%q%s, format="markdown").
2. Inspect the recorded session via riptide_session_get (include_logs=false first) and read riptide://sessions/{id}/verification for the structured 3-layer oracle output.
3. Triage each layer distinctly:
   - Layer 1 (CDP invariants): uncaught exceptions, console errors, secret leaks, and declarative predicates.
   - Layer 2 (action trace): tool sequence, required/forbidden tools, and expected outcomes.
   - Layer 3 (Then verdicts): distinguish genuine "fail" assertions from honest "unverifiable" assertions outside browser observability.
4. Inspect riptide://sessions/{id}/screenshots/{turn} or riptide://sessions/{id}/log for any failing turn before recommending fixes.`, feature, tagClause, feature, tagClause, feature, tagClause)

	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("3-layer Gherkin behavioral execution and triage for %s", feature),
		Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: text},
		}},
	}, nil
}
