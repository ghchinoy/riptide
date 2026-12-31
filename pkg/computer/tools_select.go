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
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/chromedp/chromedp"
	"google.golang.org/genai"
)

func init() {
	RegisterCustomSkill(&CustomSkill{
		Declaration: &genai.FunctionDeclaration{
			Name:        "select_option",
			Description: "Deterministically choose an option from a native HTML <select> dropdown (piercing open Shadow DOM) in a single turn without relying on headless OS popup menus. Matches the target <select> by optional coordinates (x, y in 0-1000 scale), CSS selector, accessible label/name, currently focused <select>, or the sole visible <select> on the page, then sets the matching option by value or visible label and dispatches input/change events.",
			Parameters: &genai.Schema{
				Type: genai.TypeObject,
				Properties: map[string]*genai.Schema{
					"option": {
						Type:        genai.TypeString,
						Description: "Visible option text or option value attribute to select (e.g. 'Organic (D3-Force)' or 'force').",
					},
					"selector": {
						Type:        genai.TypeString,
						Description: "Optional CSS selector or accessible label/name identifying the <select> (e.g. 'Strategy', '#strategy-select'). Omit when only one <select> is visible or one is already focused.",
					},
					"x": {
						Type:        genai.TypeNumber,
						Description: "Optional normalized horizontal coordinate (0-1000) of the <select> element.",
					},
					"y": {
						Type:        genai.TypeNumber,
						Description: "Optional normalized vertical coordinate (0-1000) of the <select> element.",
					},
				},
				Required: []string{"option"},
			},
		},
		Handler: handleSelectOption,
	})
}

type selectOptionResult struct {
	OK               bool     `json:"ok"`
	SelectedValue    string   `json:"selected_value,omitempty"`
	SelectedText     string   `json:"selected_text,omitempty"`
	SelectLabel      string   `json:"select_label,omitempty"`
	AvailableOptions []string `json:"available_options,omitempty"`
	Error            string   `json:"error,omitempty"`
}

func handleSelectOption(ctx context.Context, args map[string]any, width, height int) (any, error) {
	optionQuery, _ := args["option"].(string)
	if strings.TrimSpace(optionQuery) == "" {
		optionQuery, _ = args["value"].(string)
	}
	if strings.TrimSpace(optionQuery) == "" {
		optionQuery, _ = args["label"].(string)
	}
	optionQuery = strings.TrimSpace(optionQuery)
	if optionQuery == "" {
		return nil, fmt.Errorf("select_option requires a non-empty 'option' argument")
	}

	selector, _ := args["selector"].(string)
	selector = strings.TrimSpace(selector)

	hasCoords := false
	var px, py float64
	if x, y, err := getCoords(args, width, height); err == nil {
		px, py, hasCoords = x, y, true
	}

	log.Printf("Executing select_option: option=%q selector=%q hasCoords=%v", optionQuery, selector, hasCoords)

	payload, err := json.Marshal(map[string]any{
		"option":    optionQuery,
		"selector":  selector,
		"hasCoords": hasCoords,
		"x":         px,
		"y":         py,
	})
	if err != nil {
		return nil, err
	}

	script := fmt.Sprintf(`((cfg) => {
		function collectSelects(root, out) {
			if (!root) return;
			const nodes = root.querySelectorAll ? root.querySelectorAll('*') : [];
			for (const el of nodes) {
				if (el.tagName === 'SELECT') {
					out.push(el);
				}
				if (el.shadowRoot) {
					collectSelects(el.shadowRoot, out);
				}
			}
		}

		function getDeepElement(x, y) {
			let el = document.elementFromPoint(x, y);
			while (el && el.shadowRoot) {
				const inner = el.shadowRoot.elementFromPoint(x, y);
				if (!inner || inner === el) break;
				el = inner;
			}
			return el;
		}

		function getDeepActiveElement() {
			let el = document.activeElement;
			while (el && el.shadowRoot && el.shadowRoot.activeElement) {
				el = el.shadowRoot.activeElement;
			}
			return el;
		}

		function selectAccessibleLabel(sel) {
			const aria = (sel.getAttribute('aria-label') || '').trim();
			if (aria) return aria;
			if (sel.labels && sel.labels.length > 0) {
				return Array.from(sel.labels).map(l => (l.textContent || '').trim()).join(' ').trim();
			}
			const root = sel.getRootNode();
			if (sel.id && root && root.querySelector) {
				try {
					const lbl = root.querySelector('label[for="' + CSS.escape(sel.id) + '"]');
					if (lbl && lbl.textContent) return lbl.textContent.trim();
				} catch (_) {}
			}
			const parentLabel = sel.closest && sel.closest('label');
			if (parentLabel) {
				// Strip the select's own option text from wrapping label text.
				let txt = '';
				for (const node of parentLabel.childNodes) {
					if (node.nodeType === Node.TEXT_NODE) txt += ' ' + node.textContent;
				}
				if (txt.trim()) return txt.trim();
			}
			const prev = sel.previousElementSibling;
			if (prev && prev.textContent && prev.textContent.trim().length <= 60) {
				return prev.textContent.trim();
			}
			return (sel.name || sel.id || '').trim();
		}

		function isVisible(el) {
			const r = el.getBoundingClientRect();
			const style = window.getComputedStyle(el);
			return r.width > 0 && r.height > 0 && style.visibility !== 'hidden' && style.display !== 'none';
		}

		let target = null;
		const allSelects = [];
		collectSelects(document, allSelects);
		const visibleSelects = allSelects.filter(isVisible);

		// 1. Explicit coordinates (Shadow-DOM piercing).
		if (cfg.hasCoords) {
			const hit = getDeepElement(cfg.x, cfg.y);
			if (hit) {
				if (hit.tagName === 'SELECT') target = hit;
				else if (hit.closest) target = hit.closest('select');
			}
		}

		// 2. Explicit CSS selector or accessible label/name match.
		if (!target && cfg.selector) {
			const q = cfg.selector;
			const qLower = q.toLowerCase();
			// Try CSS selector across document + shadow roots.
			for (const sel of allSelects) {
				try {
					if (sel.matches(q)) { target = sel; break; }
				} catch (_) {}
			}
			if (!target) {
				for (const sel of visibleSelects.concat(allSelects)) {
					const lbl = selectAccessibleLabel(sel).toLowerCase();
					const id = (sel.id || '').toLowerCase();
					const name = (sel.name || '').toLowerCase();
					if (lbl === qLower || id === qLower || name === qLower ||
						(lbl && (lbl.includes(qLower) || qLower.includes(lbl.replace(/:$/, ''))))) {
						target = sel;
						break;
					}
				}
			}
		}

		// 3. Currently focused <select>.
		if (!target) {
			const active = getDeepActiveElement();
			if (active && active.tagName === 'SELECT') {
				target = active;
			}
		}

		// 4. Sole visible <select> on the page.
		if (!target && visibleSelects.length === 1) {
			target = visibleSelects[0];
		}

		// 5. Fallback: pick the unique <select> that contains a matching option.
		const needle = cfg.option.toLowerCase();
		if (!target && visibleSelects.length > 1) {
			const matching = visibleSelects.filter(sel =>
				Array.from(sel.options).some(o =>
					(o.value || '').trim().toLowerCase() === needle ||
					(o.textContent || '').trim().toLowerCase() === needle ||
					(o.textContent || '').trim().toLowerCase().includes(needle)
				)
			);
			if (matching.length === 1) {
				target = matching[0];
			}
		}

		if (!target) {
			return {
				ok: false,
				error: allSelects.length === 0
					? 'no <select> element found on page'
					: 'could not uniquely identify target <select> (found ' + allSelects.length + ' select elements; pass selector or x/y)'
			};
		}

		const opts = Array.from(target.options);
		const avail = opts.map(o => (o.textContent || '').trim() + (o.value && o.value !== (o.textContent || '').trim() ? ' [value=' + o.value + ']' : ''));
		let chosen = opts.find(o => (o.value || '').trim().toLowerCase() === needle)
			|| opts.find(o => (o.textContent || '').trim().toLowerCase() === needle)
			|| opts.find(o => (o.textContent || '').trim().toLowerCase().includes(needle))
			|| opts.find(o => (o.value || '').trim().toLowerCase().includes(needle));

		if (!chosen) {
			return {
				ok: false,
				select_label: selectAccessibleLabel(target),
				available_options: avail,
				error: 'option "' + cfg.option + '" not found in <select>; available: ' + avail.join(', ')
			};
		}

		target.focus();
		target.value = chosen.value;
		chosen.selected = true;
		target.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
		target.dispatchEvent(new Event('change', { bubbles: true, composed: true }));

		return {
			ok: true,
			selected_value: target.value,
			selected_text: (chosen.textContent || '').trim(),
			select_label: selectAccessibleLabel(target),
			available_options: avail
		};
	})(%s)`, string(payload))

	res, err := chromedp.Run(ctx, chromedp.Evaluate[selectOptionResult](script))
	if err != nil {
		return nil, fmt.Errorf("select_option evaluate failed: %w", err)
	}
	if !res.OK {
		return res, fmt.Errorf("select_option: %s", res.Error)
	}
	return res, nil
}
