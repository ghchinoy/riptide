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
	"log"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

// ToolHandler defines the function signature for a computer tool.
type ToolHandler func(ctx context.Context, args map[string]any, width, height int) (any, error)

type CustomSkill struct {
	Declaration *genai.FunctionDeclaration
	Handler     ToolHandler
}

var (
	registryMu   sync.RWMutex
	registry     = make(map[string]ToolHandler)
	customSkills []*CustomSkill
)

// RegisterTool adds a new core tool to the global registry.
func RegisterTool(name string, handler ToolHandler) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = handler
}

// RegisterCustomSkill registers a tool that extends the base Vertex AI Computer Use schema
func RegisterCustomSkill(skill *CustomSkill) {
	registryMu.Lock()
	defer registryMu.Unlock()

	// Register the handler
	registry[skill.Declaration.Name] = skill.Handler
	customSkills = append(customSkills, skill)
}

// GetCustomSkillDeclarations returns all registered custom skill declarations
func GetCustomSkillDeclarations() []*genai.FunctionDeclaration {
	registryMu.RLock()
	defer registryMu.RUnlock()

	decls := make([]*genai.FunctionDeclaration, len(customSkills))
	for i, skill := range customSkills {
		decls[i] = skill.Declaration
	}
	return decls
}

// IsToolKnown checks if a tool exists in the registry without executing it.
func IsToolKnown(name string) bool {
	registryMu.RLock()
	defer registryMu.RUnlock()
	_, ok := registry[name]
	return ok
}

// Execute handles the translation of GenAI FunctionCalls to Chromedp actions.
func Execute(ctx context.Context, call *genai.FunctionCall, width, height int) (map[string]any, error) {
	secrets := secretStoreFromContext(ctx)
	log.Printf("Execute Tool: %s Args: %+v", call.Name, secrets.RedactAny(call.Args))

	action := ""
	if call.Name == "computer" {
		if a, ok := call.Args["action"].(string); ok {
			action = a
		}
	} else {
		action = call.Name
	}

	res := map[string]any{"output": nil}

	// Fallback for "url" being passed as a top-level arg
	if action == "" && call.Args["url"] != nil {
		action = "navigate"
	}

	// Handle safety_decision if present
	if safety, ok := call.Args["safety_decision"].(map[string]any); ok {
		log.Printf("SAFETY DECISION: %v", secrets.RedactAny(safety))
		res["safety_acknowledgement"] = true
	}

	// Anti-Hallucination Alias Mapper
	aliases := map[string]string{
		"scroll_down": "scroll",
		"scroll_up":   "scroll",
		"search":      "navigate", // We map hallucinated searches to navigate
	}
	if mapped, ok := aliases[action]; ok {
		log.Printf("Intercepted alias/hallucination: mapping %s -> %s", action, mapped)

		// If it's a scroll alias, try to inject the direction argument if it doesn't exist
		if action == "scroll_down" && call.Args["direction"] == nil {
			call.Args["direction"] = "down"
		} else if action == "scroll_up" && call.Args["direction"] == nil {
			call.Args["direction"] = "up"
		}

		action = mapped
		// Note: The history mutation (which prevents the 400 error)
		// must happen in computer.go during the pre-execution phase,
		// but since `go_back` is now formally registered, it shouldn't need mapping anyway.
	}

	registryMu.RLock()
	handler, ok := registry[action]
	registryMu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("unknown action: %s", action)
	}

	// Resolve {{secret:NAME}} placeholders on a deep copy of call.Args right
	// before execution so raw secrets never enter model history or logs.
	execArgs, usedSecrets, resolveErr := secrets.ResolveArgs(call.Args)
	if resolveErr != nil {
		return res, secrets.RedactError(resolveErr)
	}
	if len(usedSecrets) > 0 {
		log.Printf("Resolved session secret placeholder(s): %v", usedSecrets)
	}

	// Enforce domain blocklist before executing navigation actions.
	if bl := domainBlocklistFromContext(ctx); bl != nil {
		if blockedErr := checkNavigationBlocklist(ctx, bl, action, execArgs); blockedErr != nil {
			res["blocked"] = true
			res["output"] = blockedErr.Error()
			res["error"] = blockedErr.Error()
			currentURL, urlErr := chromedp.Run(ctx, chromedp.Evaluate[string]("window.location.href"))
			if urlErr != nil {
				currentURL = "unknown"
			}
			res["url"] = secrets.RedactString(currentURL)
			return res, blockedErr
		}
	}

	// Dynamic Timeout Selection (TODO: move timeouts into registry metadata?)
	timeout := 20 * time.Second
	switch action {
	case "navigate", "search", "webmcp_execute_tool":
		timeout = 60 * time.Second
	case "get_page_layout", "scan_page", "get_accessibility_tree":
		timeout = 30 * time.Second
	case "webmcp_list_tools":
		timeout = 15 * time.Second
	case "key", "press_key", "hover", "hover_at":
		timeout = 10 * time.Second
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	msg, err := handler(execCtx, execArgs, width, height)
	res["output"] = secrets.RedactAny(msg)

	// Fetch actual URL
	currentURL, urlErr := chromedp.Run(ctx, chromedp.Evaluate[string]("window.location.href"))
	if urlErr != nil {
		log.Printf("Failed to get current URL: %v", urlErr)
		currentURL = "unknown"
	}
	res["url"] = secrets.RedactString(currentURL)

	return res, secrets.RedactError(err)
}

func checkNavigationBlocklist(ctx context.Context, bl *DomainBlocklist, action string, args map[string]any) *DomainBlockedError {
	switch action {
	case "navigate":
		targetURL, _ := args["url"].(string)
		if blocked, pat, host := bl.Match(targetURL); blocked {
			return &DomainBlockedError{
				Action:  action,
				URL:     targetURL,
				Host:    host,
				Pattern: pat,
			}
		}
	case "go_forward":
		histCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		hist, err := chromedp.Call(histCtx, page.GetNavigationHistory, cdp.Empty{})
		if err != nil {
			return nil
		}
		nextIdx := int(hist.CurrentIndex) + 1
		if nextIdx >= 0 && nextIdx < len(hist.Entries) {
			nextURL := hist.Entries[nextIdx].URL
			if blocked, pat, host := bl.Match(nextURL); blocked {
				return &DomainBlockedError{
					Action:  action,
					URL:     nextURL,
					Host:    host,
					Pattern: pat,
				}
			}
		}
	}
	return nil
}
