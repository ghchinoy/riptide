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
	"strings"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func init() {
	// ── Click family ────────────────────────────────────────────────────────────
	// 2.5 names: click_at, left_click, mouse_click
	// 3.5 names: click, double_click, triple_click, middle_click, right_click
	RegisterTool("mouse_click", handleMouseClick)
	RegisterTool("left_click", handleMouseClick)
	RegisterTool("click", handleMouseClick)    // 3.5
	RegisterTool("click_at", handleMouseClick) // 2.5

	RegisterTool("right_click", handleRightClick)
	RegisterTool("middle_click", handleMiddleClick)
	RegisterTool("double_click", handleDoubleClick)
	RegisterTool("triple_click", handleTripleClick) // 3.5 new

	// ── Mouse movement ──────────────────────────────────────────────────────────
	// 2.5 names: mouse_move, hover_at
	// 3.5 names: move
	RegisterTool("mouse_move", handleMouseMove)
	RegisterTool("move", handleMouseMove) // 3.5
	RegisterTool("cursor_position", handleCursorPosition)

	// ── Mouse button press/release (3.5 new) ───────────────────────────────────
	RegisterTool("mouse_down", handleMouseDown) // 3.5
	RegisterTool("mouse_up", handleMouseUp)     // 3.5

	// ── Text input ──────────────────────────────────────────────────────────────
	// 2.5 names: type_text_at, input_text
	// 3.5 names: type (no coords — uses active element)
	RegisterTool("type", handleType)         // 3.5 (also handles 2.5 with x/y)
	RegisterTool("input_text", handleType)   // 2.5
	RegisterTool("type_text_at", handleType) // 2.5

	// ── Keyboard ────────────────────────────────────────────────────────────────
	// 2.5 names: key, key_combination
	// 3.5 names: press_key, hotkey, key_down, key_up
	RegisterTool("key", handleKey)
	RegisterTool("press_key", handleKey)       // 3.5 (single key)
	RegisterTool("key_combination", handleKey) // 2.5
	RegisterTool("hotkey", handleKey)          // 3.5 (modifier combos e.g. "ctrl+c")
	RegisterTool("key_down", handleKeyDown)    // 3.5 new (press and hold)
	RegisterTool("key_up", handleKeyUp)        // 3.5 new (release held key)

	// ── Scroll ──────────────────────────────────────────────────────────────────
	// 2.5 names: scroll_document, scroll_at
	// 3.5 names: scroll (with magnitude arg in pixels)
	RegisterTool("scroll", handleScroll)
	RegisterTool("scroll_document", handleScroll) // 2.5
	RegisterTool("scroll_at", handleScroll)       // 2.5

	// ── Drag ────────────────────────────────────────────────────────────────────
	RegisterTool("drag_and_drop", handleDragAndDrop)

	// ── Hover ───────────────────────────────────────────────────────────────────
	RegisterTool("hover", handleHover)
	RegisterTool("hover_at", handleHover) // 2.5

	// ── Wait ────────────────────────────────────────────────────────────────────
	RegisterTool("wait", handleWait)
	RegisterTool("wait_5_seconds", handleWait) // 2.5

	// ── Screenshot (3.5 new explicit tool) ─────────────────────────────────────
	// The harness captures a screenshot after every action automatically;
	// this no-op handler lets the model call take_screenshot without crashing.
	RegisterTool("take_screenshot", func(_ context.Context, _ map[string]any, _, _ int) (any, error) {
		log.Printf("take_screenshot: screenshot will be captured by the harness after this turn")
		return "screenshot_captured_by_harness", nil
	})

	// ── Inspection / Layout ─────────────────────────────────────────────────────
	RegisterTool("get_computed_style", handleGetComputedStyle)
	RegisterTool("inspect_element", handleGetComputedStyle)
	RegisterTool("get_page_layout", handleGetPageLayout)
	RegisterTool("scan_page", handleGetPageLayout)
	RegisterTool("get_accessibility_tree", handleGetAccessibilityTree)

	// ── Navigation ──────────────────────────────────────────────────────────────
	RegisterTool("navigate", handleNavigateWrapper)
	RegisterTool("search", handleSearch)

	RegisterTool("open_web_browser", func(_ context.Context, _ map[string]any, _, _ int) (any, error) {
		return "browser_opened", nil
	})

	RegisterTool("go_back", func(ctx context.Context, _ map[string]any, _, _ int) (any, error) {
		log.Printf("Executing go_back")
		err := chromedp.Do(ctx, chromedp.NavigateBack())
		return "navigated_back", err
	})

	RegisterTool("go_forward", func(ctx context.Context, _ map[string]any, _, _ int) (any, error) { // 3.5 new
		log.Printf("Executing go_forward")
		// NavigateForward can hang if there is no forward history; use JS instead
		// so it is non-blocking — the browser simply stays on the current page.
		_, err := chromedp.Run(ctx, chromedp.Evaluate[any]("window.history.forward()"))
		return "navigated_forward", err
	})
}

func handleNavigateWrapper(ctx context.Context, args map[string]any, w, h int) (any, error) {
	return handleNavigate(ctx, args)
}

func handleNavigate(ctx context.Context, args map[string]any) (any, error) {
	url, _ := args["url"].(string)
	log.Printf("Navigating to: %s", url)
	err := chromedp.Do(ctx, chromedp.Navigate(url))
	return "navigated", err
}

func handleSearch(ctx context.Context, args map[string]any, w, h int) (any, error) {
	// Handle hallucinated 'search' tool by navigating to google
	searchArgs := map[string]any{"url": "https://www.google.com"}
	return handleNavigate(ctx, searchArgs)
}

func denormalize(val any, max int) float64 {
	var v float64
	switch t := val.(type) {
	case float64:
		v = t
	case int:
		v = float64(t)
	default:
		return 0
	}
	return v / 1000.0 * float64(max)
}

func getCoords(args map[string]any, width, height int) (float64, float64, error) {
	if c, ok := args["coordinate"].([]any); ok && len(c) >= 2 {
		x := denormalize(c[0], width)
		y := denormalize(c[1], height)
		return x, y, nil
	}
	if args["x"] != nil && args["y"] != nil {
		x := denormalize(args["x"], width)
		y := denormalize(args["y"], height)
		return x, y, nil
	}
	return 0, 0, fmt.Errorf("no coordinates found")
}

func handleRightClick(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Right clicking at %f, %f", x, y)
	err = chromedp.Do(ctx, chromedp.MouseClickXY(x, y, chromedp.ButtonRight))
	return "right_clicked", err
}

func handleMiddleClick(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Middle clicking at %f, %f", x, y)
	err = chromedp.Do(ctx, chromedp.MouseClickXY(x, y, chromedp.ButtonMiddle))
	return "middle_clicked", err
}

func handleDoubleClick(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Double clicking at %f, %f", x, y)
	err = chromedp.Do(ctx, chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
	return "double_clicked", err
}

// handleTripleClick is a native computer-use action (select-all equivalent on text fields).
func handleTripleClick(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Triple clicking at %f, %f", x, y)
	err = chromedp.Do(ctx, chromedp.MouseClickXY(x, y, chromedp.ClickCount(3)))
	return "triple_clicked", err
}

// handleMouseDown presses the mouse button without releasing it (used for drag start).
func handleMouseDown(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Mouse down at %f, %f", x, y)
	_, err = chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMousePressed,
		X:          x,
		Y:          y,
		Button:     input.MouseButtonLeft,
		ClickCount: 1,
	})
	return "mouse_down", err
}

// handleMouseUp releases the mouse button (used for drag end).
func handleMouseUp(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Mouse up at %f, %f", x, y)
	_, err = chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMouseReleased,
		X:          x,
		Y:          y,
		Button:     input.MouseButtonLeft,
		ClickCount: 1,
	})
	return "mouse_up", err
}

// mapNamedKey maps standard DOM key names and lower-case aliases to chromedp kb constants / characters.
func mapNamedKey(k string) string {
	switch strings.ToLower(k) {
	case "enter", "return":
		return kb.Enter // "\r"
	case "arrowup", "up":
		return kb.ArrowUp
	case "arrowdown", "down":
		return kb.ArrowDown
	case "arrowleft", "left":
		return kb.ArrowLeft
	case "arrowright", "right":
		return kb.ArrowRight
	case "escape", "esc":
		return kb.Escape
	case "tab":
		return kb.Tab
	case "backspace":
		return kb.Backspace
	case "delete", "del":
		return kb.Delete
	case "space":
		return " "
	case "home":
		return kb.Home
	case "end":
		return kb.End
	case "pageup":
		return kb.PageUp
	case "pagedown":
		return kb.PageDown
	case "f1":
		return kb.F1
	case "f2":
		return kb.F2
	case "f3":
		return kb.F3
	case "f4":
		return kb.F4
	case "f5":
		return kb.F5
	case "f6":
		return kb.F6
	case "f7":
		return kb.F7
	case "f8":
		return kb.F8
	case "f9":
		return kb.F9
	case "f10":
		return kb.F10
	case "f11":
		return kb.F11
	case "f12":
		return kb.F12
	default:
		return k
	}
}

func dispatchFullKeyEvent(ctx context.Context, rawKey string, eventType input.DispatchKeyEventType) error {
	norm := strings.ToLower(rawKey)
	var key, code string
	var vk int64

	switch norm {
	case "arrowright", "right":
		key, code, vk = "ArrowRight", "ArrowRight", 39
	case "arrowleft", "left":
		key, code, vk = "ArrowLeft", "ArrowLeft", 37
	case "arrowup", "up":
		key, code, vk = "ArrowUp", "ArrowUp", 38
	case "arrowdown", "down":
		key, code, vk = "ArrowDown", "ArrowDown", 40
	case "enter", "return":
		key, code, vk = "Enter", "Enter", 13
	case "space", " ":
		key, code, vk = " ", "Space", 32
	case "escape", "esc":
		key, code, vk = "Escape", "Escape", 27
	case "tab":
		key, code, vk = "Tab", "Tab", 9
	case "backspace":
		key, code, vk = "Backspace", "Backspace", 8
	default:
		mapped := mapNamedKey(rawKey)
		if eventType == input.DispatchKeyEventTypeKeyDown {
			return chromedp.Do(ctx, chromedp.KeyEvent(mapped))
		}
		return nil
	}

	params := input.DispatchKeyEventParams{
		Type:                  eventType,
		Key:                   key,
		Code:                  code,
		WindowsVirtualKeyCode: vk,
		NativeVirtualKeyCode:  vk,
	}
	switch key {
	case " ":
		params.Text = " "
		params.UnmodifiedText = " "
	case "Enter":
		params.Text = "\r"
		params.UnmodifiedText = "\r"
	}
	_, err := chromedp.Call(ctx, input.DispatchKeyEvent, params)
	return err
}

// handleKeyDown presses and holds a key.
func handleKeyDown(ctx context.Context, args map[string]any, _, _ int) (any, error) {
	rawKey := resolveKeyArg(args)
	log.Printf("Key down: %s", rawKey)
	err := dispatchFullKeyEvent(ctx, rawKey, input.DispatchKeyEventTypeKeyDown)
	return "key_down", err
}

// handleKeyUp releases a held key.
func handleKeyUp(ctx context.Context, args map[string]any, _, _ int) (any, error) {
	rawKey := resolveKeyArg(args)
	log.Printf("Key up: %s", rawKey)
	err := dispatchFullKeyEvent(ctx, rawKey, input.DispatchKeyEventTypeKeyUp)
	return "key_up", err
}

// resolveKeyArg extracts the key string from action args, supporting all arg name variants.
func resolveKeyArg(args map[string]any) string {
	for _, field := range []string{"key", "text", "value", "keys"} {
		if v, ok := args[field].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func handleMouseMove(ctx context.Context, args map[string]any, width, height int) (any, error) {
	// mouse_move is functionally identical to hover in our implementation
	return handleHover(ctx, args, width, height)
}

func handleCursorPosition(ctx context.Context, args map[string]any, width, height int) (any, error) {
	// CDP doesn't have a reliable way to query absolute mouse position on demand without
	// injecting tracking into the DOM ahead of time.
	// Since we are the only thing moving the mouse via tools, we track the last dispatched coordinate.
	normalized := []int{
		int((lastMouseX / float64(width)) * 1000),
		int((lastMouseY / float64(height)) * 1000),
	}
	return normalized, nil
}

var (
	lastMouseX float64
	lastMouseY float64
)

func handleMouseClick(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Clicking at %f, %f", x, y)
	if winInfo, err := chromedp.Run(ctx, chromedp.Evaluate[string](`"win:" + window.innerWidth + "x" + window.innerHeight + " vp:" + document.documentElement.clientWidth + "x" + document.documentElement.clientHeight`)); err == nil {
		log.Printf("Dimension Info: %s", winInfo)
	}
	if elementAt, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf("document.elementFromPoint(%f, %f)?.tagName || 'NONE'", x, y))); err == nil {
		log.Printf("Element at click coords: %s", elementAt)
	}
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(x, y)); err != nil {
		return nil, err
	}
	_ = chromedp.Do(ctx, chromedp.Sleep(100*time.Millisecond))
	foundTag, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`
			(function(x, y) {
				const RADIUS = 100;
				let bestCandidate = null;
				let minDist = Infinity;
				function getDeepElement(x, y) {
					let el = document.elementFromPoint(x, y);
					while (el && el.shadowRoot) {
						const inner = el.shadowRoot.elementFromPoint(x, y);
						if (!inner || inner === el) break;
						el = inner;
					}
					return el;
				}
				function getDist(rect) {
					const centerX = rect.left + rect.width / 2;
					const centerY = rect.top + rect.height / 2;
					return Math.hypot(centerX - x, centerY - y);
				}
				let hit = getDeepElement(x, y);
				if (hit && (hit.tagName === 'INPUT' || hit.tagName === 'TEXTAREA' || hit.tagName === 'BUTTON' || hit.tagName === 'SELECT' || hit.tagName === 'A' || hit.hasAttribute('tabindex'))) {
					hit.focus();
					if (hit.tagName === 'BUTTON' || hit.tagName === 'SELECT' || (hit.tagName === 'INPUT' && (hit.type === 'submit' || hit.type === 'range'))) {
						return "DIRECT->" + hit.tagName + " (FOCUSED)";
					}
					return "DIRECT->" + hit.tagName;
				}
				const candidates = document.querySelectorAll('input, textarea, button, select, [tabindex], [role="button"], [role="slider"]');
				candidates.forEach(el => {
					const rect = el.getBoundingClientRect();
					if (rect.width === 0 || rect.height === 0) return;
					const dist = getDist(rect);
					if (dist < RADIUS && dist < minDist) {
						minDist = dist;
						bestCandidate = el;
					}
				});
				if (bestCandidate) {
					bestCandidate.focus();
					bestCandidate.scrollIntoView({ behavior: 'instant', block: 'center', inline: 'center' });
					return "PROXIMITY(" + Math.round(minDist) + "px)->" + bestCandidate.tagName;
				}
				return hit ? hit.tagName + " (No Target Found)" : "NONE";
			})(%f, %f)
		`, x, y)))
	if err == nil {
		log.Printf("JS Focus Result: %s", foundTag)
	}
	return "clicked", err
}

func handleType(ctx context.Context, args map[string]any, width, height int) (any, error) {
	if args["x"] != nil && args["y"] != nil {
		if _, err := handleMouseClick(ctx, args, width, height); err != nil {
			return nil, err
		}
		_ = chromedp.Do(ctx, chromedp.Sleep(100*time.Millisecond))
	}
	if activeTag, err := chromedp.Run(ctx, chromedp.Evaluate[string](`(() => {
		let el = document.activeElement;
		while (el && el.shadowRoot && el.shadowRoot.activeElement) {
			el = el.shadowRoot.activeElement;
		}
		return el ? el.tagName : 'NONE';
	})()`)); err == nil {
		log.Printf("Active element tag: %s", activeTag)
	}
	text, _ := args["text"].(string)
	if text == "" {
		text, _ = args["value"].(string)
	}
	clearBefore, _ := args["clear_before_typing"].(bool)
	pressEnter, _ := args["press_enter"].(bool)

	log.Printf("Typing: %s", secretStoreFromContext(ctx).RedactString(text))
	status, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`
		(function(txt, clearBefore) {
			let el = document.activeElement;
			while (el && el.shadowRoot && el.shadowRoot.activeElement) {
				el = el.shadowRoot.activeElement;
			}
			if (el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA')) {
				const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
				const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
				const original = clearBefore ? '' : (el.value || '');
				let nextVal = original + txt;
				let caret = nextVal.length;
				try {
					const start = clearBefore ? 0 : (el.selectionStart ?? original.length);
					const end = clearBefore ? 0 : (el.selectionEnd ?? original.length);
					nextVal = original.substring(0, start) + txt + original.substring(end);
					caret = start + txt.length;
				} catch (_) {
					// Input types like email/number disallow selectionStart.
				}
				if (setter) {
					setter.call(el, nextVal);
				} else {
					el.value = nextVal;
				}
				try {
					el.selectionStart = el.selectionEnd = caret;
				} catch (_) {}
				el.dispatchEvent(new InputEvent('input', { bubbles: true, composed: true, data: txt, inputType: 'insertText' }));
				el.dispatchEvent(new Event('change', { bubbles: true, composed: true }));
				return "injected";
			}
			return "not_input";
		})(%q, %t)
	`, text, clearBefore)))
	if err != nil {
		return "typed", err
	}
	if status == "not_input" && text != "" {
		if err := chromedp.Do(ctx, chromedp.KeyEvent(text)); err != nil {
			return "typed", err
		}
	}
	if pressEnter {
		if err := dispatchFullKeyEvent(ctx, "Enter", input.DispatchKeyEventTypeKeyDown); err != nil {
			return "typed", err
		}
		if err := dispatchFullKeyEvent(ctx, "Enter", input.DispatchKeyEventTypeKeyUp); err != nil {
			return "typed", err
		}
	}
	return "typed", nil
}

func handleKey(ctx context.Context, args map[string]any, _, _ int) (any, error) {
	rawKey := resolveKeyArg(args)
	log.Printf("Pressing Key: %s", rawKey)
	if err := dispatchFullKeyEvent(ctx, rawKey, input.DispatchKeyEventTypeKeyDown); err != nil {
		return nil, err
	}
	err := dispatchFullKeyEvent(ctx, rawKey, input.DispatchKeyEventTypeKeyUp)
	return "pressed", err
}

func handleScroll(ctx context.Context, args map[string]any, width, height int) (any, error) {
	dx := 0.0
	dy := 0.0

	// 2.5-style: delta_x / delta_y
	if v, ok := args["delta_x"].(float64); ok {
		dx = v
	}
	if v, ok := args["delta_y"].(float64); ok {
		dy = v
	}

	// 3.5-style: direction + magnitude (pixels, denormalized).
	// Default magnitude matches the old fixed 500 px.
	if direction, ok := args["direction"].(string); ok {
		magnitude := 500.0
		if m, ok := args["magnitude"].(float64); ok && m > 0 {
			// The reference impl denormalizes magnitude the same way as coordinates.
			switch direction {
			case "up", "down":
				magnitude = denormalize(m, height)
			case "left", "right":
				magnitude = denormalize(m, width)
			}
		}
		switch direction {
		case "down":
			dy = magnitude
		case "up":
			dy = -magnitude
		case "left":
			dx = -magnitude
		case "right":
			dx = magnitude
		}
	}

	// scroll_at / scroll_document with explicit x,y target coordinates (2.5-style)
	if args["x"] != nil && args["y"] != nil && dx == 0 && dy == 0 {
		x, y, _ := getCoords(args, width, height)
		log.Printf("Scrolling to coordinate: %f, %f", x, y)
		_, err := chromedp.Run(ctx, chromedp.Evaluate[any](fmt.Sprintf("window.scrollTo(%f, %f)", x, y)))
		return "scrolled_to_coords", err
	}

	log.Printf("Scrolling by delta: dx=%f, dy=%f", dx, dy)
	_, err := chromedp.Run(ctx, chromedp.Evaluate[any](
		fmt.Sprintf("window.scrollBy({top: %f, left: %f, behavior: 'smooth'})", dy, dx)))
	if err != nil {
		return nil, err
	}
	err = chromedp.Do(ctx, chromedp.Sleep(500*time.Millisecond))
	return "scrolled", err
}

func handleWait(ctx context.Context, args map[string]any, _, _ int) (any, error) {
	seconds := 2.0
	if s, ok := args["seconds"].(float64); ok {
		seconds = s
	} else if s, ok := args["value"].(float64); ok {
		seconds = s
	}
	log.Printf("Waiting for %f seconds", seconds)
	// Use float64 multiplication before converting to Duration to avoid truncation
	// of sub-second values (e.g. 0.1s → 100ms, not 0s).
	err := chromedp.Do(ctx, chromedp.Sleep(time.Duration(seconds*float64(time.Second))))
	return "waited", err
}

func parseCoordPair(val any, width, height int) (float64, float64, bool) {
	switch c := val.(type) {
	case []any:
		if len(c) >= 2 {
			return denormalize(c[0], width), denormalize(c[1], height), true
		}
	case map[string]any:
		if c["x"] != nil && c["y"] != nil {
			return denormalize(c["x"], width), denormalize(c["y"], height), true
		}
	}
	return 0, 0, false
}

// getDragCoords extracts and denormalizes start and end coordinates for
// drag_and_drop, supporting Gemini's current start_x/start_y/end_x/end_y
// schema alongside legacy x/y/destination_x/destination_y and coordinate-pair
// forms (start_coordinate/end_coordinate, from/to).
func getDragCoords(args map[string]any, width, height int) (x1, y1, x2, y2 float64, err error) {
	var hasStart bool
	switch {
	case args["start_x"] != nil && args["start_y"] != nil:
		x1 = denormalize(args["start_x"], width)
		y1 = denormalize(args["start_y"], height)
		hasStart = true
	case args["start_coordinate"] != nil:
		x1, y1, hasStart = parseCoordPair(args["start_coordinate"], width, height)
	case args["from"] != nil:
		x1, y1, hasStart = parseCoordPair(args["from"], width, height)
	default:
		if sx, sy, gErr := getCoords(args, width, height); gErr == nil {
			x1, y1, hasStart = sx, sy, true
		}
	}
	if !hasStart {
		return 0, 0, 0, 0, fmt.Errorf("no start coordinates found (expected start_x/start_y or x/y)")
	}

	var hasEnd bool
	switch {
	case args["end_x"] != nil && args["end_y"] != nil:
		x2 = denormalize(args["end_x"], width)
		y2 = denormalize(args["end_y"], height)
		hasEnd = true
	case args["destination_x"] != nil && args["destination_y"] != nil:
		x2 = denormalize(args["destination_x"], width)
		y2 = denormalize(args["destination_y"], height)
		hasEnd = true
	case args["end_coordinate"] != nil:
		x2, y2, hasEnd = parseCoordPair(args["end_coordinate"], width, height)
	case args["destination_coordinate"] != nil:
		x2, y2, hasEnd = parseCoordPair(args["destination_coordinate"], width, height)
	case args["to"] != nil:
		x2, y2, hasEnd = parseCoordPair(args["to"], width, height)
	}
	if !hasEnd {
		return 0, 0, 0, 0, fmt.Errorf("missing destination coordinates (expected end_x/end_y or destination_x/destination_y)")
	}
	return x1, y1, x2, y2, nil
}

func handleDragAndDrop(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x1, y1, x2, y2, err := getDragCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	log.Printf("Dragging from (%f, %f) to (%f, %f)", x1, y1, x2, y2)
	if elementStart, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf("document.elementFromPoint(%f, %f)?.tagName || 'NONE'", x1, y1))); err == nil {
		log.Printf("Element at drag start: %s", elementStart)
	}
	if elementEnd, err := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf("document.elementFromPoint(%f, %f)?.tagName || 'NONE'", x2, y2))); err == nil {
		log.Printf("Element at drag end: %s", elementEnd)
	}
	if _, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type: input.DispatchMouseEventTypeMouseMoved,
		X:    x1,
		Y:    y1,
	}); err != nil {
		return "dragged", err
	}
	if _, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMousePressed,
		X:          x1,
		Y:          y1,
		Button:     input.MouseButtonLeft,
		ClickCount: 1,
	}); err != nil {
		return "dragged", err
	}
	if err := chromedp.Do(ctx, chromedp.Sleep(50*time.Millisecond)); err != nil {
		return "dragged", err
	}

	// Interpolate intermediate pointer moves while holding the left button
	// (Buttons: 1) so canvas/SVG drag thresholds and pointer-capture resize
	// handles track the drag smoothly in a single turn.
	const dragSteps = 8
	for step := 1; step <= dragSteps; step++ {
		t := float64(step) / float64(dragSteps)
		mx := x1 + (x2-x1)*t
		my := y1 + (y2-y1)*t
		if _, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:    input.DispatchMouseEventTypeMouseMoved,
			X:       mx,
			Y:       my,
			Buttons: 1,
		}); err != nil {
			return "dragged", err
		}
		if err := chromedp.Do(ctx, chromedp.Sleep(20*time.Millisecond)); err != nil {
			return "dragged", err
		}
	}

	if _, err := chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type:       input.DispatchMouseEventTypeMouseReleased,
		X:          x2,
		Y:          y2,
		Button:     input.MouseButtonLeft,
		ClickCount: 1,
	}); err != nil {
		return "dragged", err
	}
	lastMouseX = x2
	lastMouseY = y2
	_ = chromedp.Do(ctx, chromedp.Sleep(100*time.Millisecond))
	return "dragged", nil
}

func handleHover(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	lastMouseX = x
	lastMouseY = y
	log.Printf("Hovering at (%f, %f)", x, y)
	_, err = chromedp.Call(ctx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
		Type: input.DispatchMouseEventTypeMouseMoved,
		X:    x,
		Y:    y,
	})
	return "hovered", err
}

func handleGetComputedStyle(ctx context.Context, args map[string]any, width, height int) (any, error) {
	x, y, err := getCoords(args, width, height)
	if err != nil {
		return nil, err
	}
	log.Printf("Inspecting element at (%f, %f)", x, y)
	style, err := chromedp.Run(ctx, chromedp.Evaluate[map[string]any](fmt.Sprintf(`
		(function(x, y) {
			const el = document.elementFromPoint(x, y);
			if (!el) return { error: "no element at coordinates" };
			const computed = window.getComputedStyle(el);
			const rect = el.getBoundingClientRect();
			return {
				tagName: el.tagName,
				id: el.id,
				className: el.className,
				value: el.value,
				innerText: el.innerText,
				ariaValueNow: el.getAttribute('aria-valuenow'),
				ariaLabel: el.getAttribute('aria-label'),
				computedStyle: {
					margin: computed.margin,
					padding: computed.padding,
					color: computed.color,
					backgroundColor: computed.backgroundColor,
					display: computed.display,
					visibility: computed.visibility,
					opacity: computed.opacity,
					border: computed.border
				},
				rect: {
					top: rect.top,
					left: rect.left,
					width: rect.width,
					height: rect.height
				}
			};
		})(%f, %f)
	`, x, y)))
	return style, err
}

func handleGetPageLayout(ctx context.Context, args map[string]any, width, height int) (any, error) {
	log.Printf("Scanning page for interactive elements...")
	elements, err := chromedp.Run(ctx, chromedp.Evaluate[[]any](`
		(function() {
			const selector = 'button, input, textarea, select, a, [role="button"], [role="checkbox"], [role="slider"], [role="tab"], [tabindex]';
			const results = [];
			const seen = new Set();

			function collect(root, inShadow) {
				if (!root || !root.querySelectorAll) return;
				const nodes = root.querySelectorAll('*');
				for (let i = 0; i < nodes.length; i++) {
					const el = nodes[i];
					if (el.matches && el.matches(selector) && !seen.has(el)) {
						seen.add(el);
						const rect = el.getBoundingClientRect();
						if (rect.width > 0 && rect.height > 0) {
							const cls = typeof el.className === 'string' ? el.className : (el.getAttribute('class') || '');
							const label = (el.innerText || '').trim() || el.ariaLabel || el.getAttribute('aria-label') || el.placeholder || el.value || "unlabeled";
							const entry = {
								tagName: el.tagName,
								id: el.id,
								className: cls,
								innerText: label,
								role: el.getAttribute('role'),
								type: el.getAttribute('type'),
								rect: {
									x: Math.round(rect.left),
									y: Math.round(rect.top),
									width: Math.round(rect.width),
									height: Math.round(rect.height)
								},
								// Normalized for Gemini (0-1000)
								center_normalized: [
									Math.round((rect.left + rect.width / 2) / window.innerWidth * 1000),
									Math.round((rect.top + rect.height / 2) / window.innerHeight * 1000)
								]
							};
							if (inShadow) {
								entry.in_shadow_dom = true;
							}
							results.push(entry);
						}
					}
					if (el.shadowRoot) {
						collect(el.shadowRoot, true);
					}
				}
			}

			collect(document, false);
			return results;
		})()
	`))
	return elements, err
}
