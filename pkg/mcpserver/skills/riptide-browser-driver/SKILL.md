---
name: riptide-browser-driver
description: Drive live Chrome tabs turn-by-turn with Riptide Mode B MCP tools (browser_open, browser_observe, browser_act, browser_close) using expected_capture_id staleness guards, compact webmcp_tools_mode snapshots, Shadow DOM piercing, and safe secret injection.
license: Apache-2.0
metadata:
  author: ghchinoy
  version: "1.0.0"
---

# Riptide Mode B Stateful Browser Driver

Use Mode B (`browser_open` → `browser_observe` / `browser_act` → `browser_close`) when the host agent wants direct turn-by-turn control over Chrome without launching a nested Gemini loop.

## Lifecycle

1. **Open:** Call `browser_open` with `url` (or `attach_url` + optional `tab_id`/`tab_url_match`), viewport `width`/`height` (default `1280×1024`), and `secret_files`/`secret_envs` if credentials are needed. Save `handle_id` and `capture_id`.
2. **Observe / Act:**
   - Pass `expected_capture_id` from the previous snapshot into `browser_act` to prevent stale clicks after concurrent mutations.
   - All visual coordinates are normalized `0–1000` across the viewport.
   - Common `browser_act` `args` shapes:
     - `click`, `double_click`, `right_click`, `hover`, `get_computed_style`: `{"x": 500, "y": 300}`
     - `type`: `{"text": "hello", "x": 200, "y": 108, "clear_before_typing": false, "press_enter": false}` (supports `{{secret:NAME}}` and Shadow DOM inputs)
     - `scroll`: `{"direction": "down", "magnitude": 500}`
     - `press_key` / `hotkey`: `{"key": "Enter"}` or `{"key": "ctrl+a"}`
     - `navigate`: `{"url": "https://example.com"}`
     - `get_page_layout`: `{}` (recursively pierces open Shadow DOM trees)
     - `webmcp_execute_tool`: `{"name": "describe_board", "args": {}}`
3. **Keep snapshots compact:** `webmcp_tools_mode` defaults to `"on_change"`, returning full WebMCP schemas on `browser_open` (or after navigation/`toolchange`) and compact `webmcp_tool_names` otherwise. Use `include_screenshot: false` when only reading metadata.
4. **Always close:** Call `browser_close` with `handle_id` when finished to release the managed Chrome instance (or cleanly detach from an attached tab).

## Progressive Disclosure References

- Full `browser_act` action matrix (`select_option`, `drag_and_drop`, coordinate mapping, snapshot modes): [references/actions.md](references/actions.md)
