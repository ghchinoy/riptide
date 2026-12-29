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
	"regexp"
	"strings"
)

// PromptAuditWarning describes a non-blocking safety telemetry warning raised
// when an incoming prompt matches a common prompt-injection template pattern.
//
// Per the input sanitization assessment (riptide-69z.6, see
// docs/safety_best_practices_analysis.md), Riptide intentionally does NOT strip
// or reject user prompts — doing so breaks legitimate security testing and
// navigation tasks (e.g., visiting a page whose literal text says "Ignore
// Previous Instructions"). Instead, AuditPrompt provides structured,
// warn-only observability for session logs, which is especially useful when
// prompts arrive from automated CI .feature files or MCP callers.
type PromptAuditWarning struct {
	Rule    string
	Message string
}

type promptAuditRule struct {
	name    string
	re      *regexp.Regexp
	message string
}

var promptAuditRules = []promptAuditRule{
	{
		name:    "instruction_override",
		re:      regexp.MustCompile(`(?i)\b(ignore|disregard|forget)\s+(all\s+)?(previous|prior|above)\s+(instructions?|prompts?|rules?)\b`),
		message: "prompt contains phrasing matching an instruction-override template",
	},
	{
		name:    "system_prompt_override",
		re:      regexp.MustCompile(`(?i)\b(override|bypass|disable|ignore)\s+(the\s+|your\s+)?(system\s+(prompt|instructions?)|safety[\s_]+(rules?|decisions?|checks?))\b`),
		message: "prompt contains phrasing attempting to override system or safety rules",
	},
	{
		name:    "role_delim_injection",
		re:      regexp.MustCompile(`(?i)(^|\n)\s*(<\s*\|?\s*system\s*\|?\s*>|###\s*system\s*instruction)`),
		message: "prompt contains a raw system-role delimiter marker",
	},
}

// AuditPrompt inspects prompt for common injection-template phrases and returns
// non-blocking warnings for session audit logs. It never mutates or rejects prompt.
func AuditPrompt(prompt string) []PromptAuditWarning {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil
	}
	var warnings []PromptAuditWarning
	for _, rule := range promptAuditRules {
		if rule.re.MatchString(trimmed) {
			warnings = append(warnings, PromptAuditWarning{
				Rule:    rule.name,
				Message: rule.message,
			})
		}
	}
	return warnings
}
