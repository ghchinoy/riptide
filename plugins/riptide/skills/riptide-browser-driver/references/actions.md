# Mode B `browser_act` Action Reference

All spatial coordinates use Riptide's normalized **`0–1000`** coordinate system (mapped automatically to the active viewport dimensions, default `1280×1024`).

## Action Matrix

| Action | Required / Common `args` | Behavior Notes |
|---|---|---|
| `click` | `{"x": 500, "y": 300}` | Deep Shadow DOM hit-testing with proximity assist (native `<select>` and `<a>` bypass proximity snapping). |
| `double_click` / `right_click` / `middle_click` / `hover` | `{"x": 500, "y": 300}` | Dispatches pointer events at denormalized coordinates. |
| `type` | `{"text": "hello", "x": 200, "y": 108, "clear_before_typing": false, "press_enter": false}` | Focuses target (piercing open Shadow DOM), supports `{{secret:NAME}}` substitution, and redacts secret values from responses. |
| `select_option` | `{"x": 300, "y": 400, "value": "medium"}` or `{"selector": "select#size", "label": "Medium"}` | Pierces open Shadow DOM and dispatches native `input` + `change` events on `<select>` elements without OS popup overlay issues. |
| `drag_and_drop` | `{"start_x": 200, "start_y": 300, "end_x": 600, "end_y": 300}` | Interpolates 8 intermediate `mouseMoved` steps between start and end for canvas, SVG, and drag-and-drop pointer capture. Also accepts `x`/`y`/`destination_x`/`destination_y`. |
| `scroll` | `{"direction": "down", "magnitude": 500}` | Scrolls viewport or container at optional `x`/`y` anchor (`up`, `down`, `left`, `right`). |
| `press_key` / `hotkey` | `{"key": "Enter"}` or `{"key": "ctrl+a"}` | Dispatches keyboard key or modifier chord. |
| `navigate` / `go_back` / `go_forward` | `{"url": "https://example.com"}` (`navigate`) | Respects configured domain blocklists. |
| `wait` | `{"seconds": 2}` | Bounded pause for asynchronous UI transitions. |
| `get_page_layout` | `{}` | Recursively traverses open Shadow DOM trees and returns normalized bounding boxes, roles, and labels for interactive controls. |
| `get_computed_style` | `{"x": 500, "y": 300}` | Returns exact computed CSS properties (`color`, `backgroundColor`, `display`, `visibility`, `fontSize`, etc.) for precision verification. |
| `webmcp_execute_tool` | `{"name": "tool_name", "args": {...}}` | Invokes a page-registered WebMCP tool with fail-closed `consequentialHint` enforcement. |

## Snapshot & Concurrency Hygiene

- **Staleness Guard (`expected_capture_id`):** Always echo the `capture_id` returned by `browser_open` or the previous `browser_observe`/`browser_act` call. If the page mutated concurrently, Riptide rejects the stale action so you can re-observe before clicking.
- **Compact WebMCP Snapshots (`webmcp_tools_mode`):** Defaults to `"on_change"` — full JSON tool schemas appear on `browser_open` and after navigation or `toolchange`; steady-state turns return compact `webmcp_tool_names`. Pass `"full"` to force full schemas or `"none"` to omit them.
- **Skip redundant pixels:** Pass `include_screenshot: false` when only reading layout/style/WebMCP state.
