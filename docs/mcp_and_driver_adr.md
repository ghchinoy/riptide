# ADR: Riptide MCP Exposure & Pluggable Desktop Driver Architecture

- **Status:** Accepted & Implemented (Mode A + Mode B MCP Server, `Driver` Interface + `MCPDriver`, Swift macOS Companion)
- **Date:** 2026-12-21 (updated 2026-12-29)
- **Beads Epics:** `riptide-97u` (core MCP & Driver architecture), `riptide-pk3` (native macOS companion `riptide-macos-driver`), `riptide-9w9` (`mcpkit` productionization)
- **SDKs:** `github.com/modelcontextprotocol/go-sdk` (`v1.9.1`), `google.golang.org/genai` (`v1.85.0`)

---

## 1. Context & Problem Statement

Riptide v0.3.0 is a standalone Go CLI harness (`riptide run`, `riptide test`, `riptide webmcp`, `riptide viewer`) focused on headless Chrome and Chrome 159+ WebMCP (`document.modelContext`). Two high-value capabilities are missing:

1. **MCP Server Exposure (`riptide-97u.1`):** Host agent environments such as Google Antigravity (`agy`), Claude Code, Cursor, and Gemini CLI orchestrate local tools over the Model Context Protocol (MCP). Without a native `riptide mcp` server, host agents must shell out to CLI commands and parse stdout instead of receiving typed JSON schemas, structured verdicts, and multimodal `ImageContent` screenshots.
2. **Desktop Application Automation (`riptide-97u.2`, `riptide-97u.3`):** `google.golang.org/genai` (`v1.85.0`) exposes `genai.EnvironmentDesktop` (`ENVIRONMENT_DESKTOP`), enabling native coordinate-based desktop grounding alongside browser automation. Earlier prototyping explored CGo/RobotGo bindings inside Riptide, but external tools such as [`cua-driver`](https://github.com/trycua/cua) demonstrate that an OS driver speaking MCP over `stdio` provides clean desktop control without pulling CGo or Rust into a pure-Go CLI binary.

---

## 2. Decision 1 — Dual-Mode MCP Server (`riptide mcp`)

Riptide adds a single `riptide mcp` subcommand powered by the official `github.com/modelcontextprotocol/go-sdk/mcp` over `StdioTransport`, configurable via `--mode full | orchestrator | driver` (default: `full`).

### Mode A: Orchestration & Inspection Tools (`orchestrator`)
Exposes Riptide's unique harness capabilities to any host agent:

| Tool | Read-Only | Purpose |
| :--- | :---: | :--- |
| `riptide_sessions_list` | Yes | List recorded sessions in `sessions/` (status, model, turns, WebMCP count, alerts, GIF/MP4 flags). |
| `riptide_session_get` | Yes | Inspect full parsed session turns, telemetry, alerts, and `verification.json` 3-layer verdicts. |
| `riptide_webmcp_list` | Yes | Inspect WebMCP diagnostics (`document.modelContext`, `Permissions-Policy`, CDP `Page.getOriginTrials`) and list page tools on a URL or `--attach` CDP tab. |
| `riptide_webmcp_call` | No | Invoke a named WebMCP page tool directly; enforces fail-closed `consequentialHint` protection unless `allow_consequential: true` is explicitly passed. |
| `riptide_run` | No | Execute a full Gemini computer-use or Gherkin `.feature` session (`--video`, `--gif`, `--invariants`, `--verify`, file/env secrets) and return `session_id` + structured verification verdict. |

### Mode B: Stateful Low-Level Browser & WebMCP Driver Tools (`driver`)
Allows an external orchestrator (such as Antigravity) to drive Chrome + WebMCP turn-by-turn without spawning a nested Gemini loop:

| Tool | Read-Only | Purpose |
| :--- | :---: | :--- |
| `browser_open` | No | Launch managed headless Chrome (or attach cleanly via `attach_url` + `WithDetachOnCancel`), enforce viewport (`1280x1024`), navigate to `url`, and return `handle_id`, `capture_id`, `webmcp_tools`, and live PNG `ImageContent`. |
| `browser_observe` | Yes | Capture a fresh synchronized snapshot (`capture_id`, `url`, `title`, optional `axt`, `webmcp_tools`, and PNG `ImageContent`) for an open `handle_id`. |
| `browser_act` | No | Dispatch any Riptide computer-use or WebMCP action (`click`, `double_click`, `type`, `scroll`, `navigate`, `press_key`, `hotkey`, `webmcp_execute_tool`, etc.) through `computer.Execute` — inheriting Shadow DOM typing, Euclidean aim assist, secret substitution, and WebMCP safety gates — with optional `expected_capture_id` staleness guard and post-action PNG `ImageContent`. |
| `browser_close` | No | Close a managed browser handle (or cleanly detach from an attached user tab). All handles also close automatically when the MCP server exits. |

### Security Boundaries
1. **No Raw Secrets in MCP Tool Arguments:** `riptide_run` and `browser_open` accept `secret_files` (`NAME=/path/to/file`) and `secret_envs` (`NAME=ENV_VAR`) loaded into `computer.SecretStore`. Raw secret values never cross MCP JSON-RPC logs or model context; `SecretRedactor` scrubs all outputs.
2. **Fail-Closed Consequential WebMCP Actions:** Both `riptide_webmcp_call` and `browser_act` (`webmcp_execute_tool`) reject tools with `annotations.consequentialHint=true` unless the caller explicitly sets `allow_consequential: true`.
3. **Log Hygiene on `stdio`:** Because MCP `stdio` uses `os.Stdout` exclusively for JSON-RPC frames, `riptide mcp` redirects Go's standard `log` output to `os.Stderr` (never polluting `stdout`).
4. **Stale-Frame Protection:** Mode B stamps every observation with a monotonic `capture_id` (`cap-N`). If a caller passes `expected_capture_id` to `browser_act` and the page has since been re-observed or mutated, the driver rejects the stale action cleanly.

---

## 3. Decision 2 — Unified `Driver` Interface & Swift Companion Architecture (`riptide-97u.2`)

To support desktop apps (`genai.EnvironmentDesktop`) cleanly alongside Chrome (`genai.EnvironmentBrowser`) without compromising Riptide's `CGO_ENABLED=0` GoReleaser single-binary build, `pkg/computer` will decouple browser mechanics behind a minimal `Driver` interface:

```go
type Observation struct {
    CaptureID   string
    Screenshot  []byte          // PNG viewport/window bytes
    Width       int
    Height      int
    Location    string          // URL (browser) or bundleID/windowTitle (desktop)
    AXTreeJSON  string          // Normalized semantic tree (Chrome AX or macOS AXUIElement)
    WebMCPTools []WebMCPTool    // Populated by browser drivers; empty for desktop drivers
}

type Driver interface {
    Environment() genai.Environment // EnvironmentBrowser or EnvironmentDesktop
    Observe(ctx context.Context, opts ObserveOptions) (*Observation, error)
    Act(ctx context.Context, action string, args map[string]any) (map[string]any, error)
    Close() error
}
```

### Three Interchangeable Implementations

```
                ┌──────────────────────────────────────────┐
                │      pkg/computer Harness Core           │
                │  (Observe-Reason-Act, Secrets, 3-Layer   │
                │   Verification, Gherkin, Session Viewer) │
                └────────────────────┬─────────────────────┘
                                     │ Driver interface
         ┌───────────────────────────┼───────────────────────────┐
         ▼                           ▼                           ▼
┌─────────────────┐       ┌─────────────────────┐     ┌─────────────────────────┐
│ ChromedpDriver  │       │  MCPDriver (Client) │     │  MCPDriver (Client)     │
│  (built-in Go)  │       │  → cua-driver mcp   │     │  → riptide-macos-driver │
├─────────────────┤       ├─────────────────────┤     ├─────────────────────────┤
│ • Web & WebMCP  │       │ • macOS/Win/Linux   │     │ • Native Swift .app     │
│ • CDP Screencast│       │ • Background no-    │     │ • Bundle ID for macOS   │
│ • CDP Invariants│       │   foreground input  │     │   TCC permissions       │
└─────────────────┘       └─────────────────────┘     │ • ScreenCaptureKit +    │
                                                      │   AXUIElement + CGEvent │
                                                      │ • Usable standalone in  │
                                                      │   Antigravity via MCP!  │
                                                      └─────────────────────────┘
```

### Why a Swift Companion App over CGo Is the Right Native macOS Design
1. **Pure-Go `CGO_ENABLED=0` Release Pipeline Preserved:** `.goreleaser.yml` continues cross-compiling `darwin`/`linux` (`amd64`/`arm64`) with zero CGo toolchain dependencies.
2. **First-Class macOS TCC Permissions:** macOS Accessibility and Screen Recording permissions bind cleanly to a signed `.app` bundle (`com.ghchinoy.riptide-macos-driver`) rather than inheriting permissions from whichever terminal emulator launched a Go binary.
3. **Modern Apple Frameworks Without Bridge Code:** Swift calls `ScreenCaptureKit` (macOS 12.3+, replacing deprecated `CGWindowListCreateImage`), `AXUIElementCopyAttributeValue` (for SwiftUI / AppKit / Flutter AX trees), `NSWorkspace.shared.frontmostApplication` (focus-loss safety guard), and `CGEvent` natively.
4. **Shared Wire Contract with `cua-driver`:** By speaking MCP over `stdio` (exposing `list_windows`, `observe_window`, `act_window`, `permissions_status`), the Swift companion app interoperates with Riptide's `MCPDriver` **and** can be plugged directly into Antigravity (`agy mcp add riptide-macos ...`) independently. Meanwhile, `cua-driver` plugs into the same `MCPDriver` (via a thin tool-name adapter) whenever cross-platform or background no-foreground input is needed.

### Implementation Status
1. **Phase 1 (Shipped — `riptide-97u.1`, `97u.4`, `97u.6`, `97u.8`, `97u.10`, `97u.11`):** `pkg/mcpserver` + `riptide mcp` (Mode A + Mode B) with compact `webmcp_tools_mode` snapshots, Shadow DOM piercing in `get_page_layout`, compiled-binary `stdio` E2E tests, and client setup docs ([docs/mcp.md](mcp.md)). Ongoing productionization (`mcpkit` telemetry, SEP-2640 skills, HTTP mode) is tracked in `riptide-9w9`.
2. **Phase 2 (Shipped — `riptide-97u.2`):** Extracted `pkg/computer.Driver` + `ChromedpDriver` (`pkg/computer/driver.go`), implemented `MCPDriver` (`pkg/computer/driver_mcp.go`) with auto-detected `ProfileRiptideMacOS` / `ProfileCUADriver`, 0–1000 denormalization, and `SecretStore` redaction, and wired `genai.EnvironmentDesktop` + `--driver` / `--driver-cmd` / `--target-app` into `computer.Run` and `cmd/run.go`.
3. **Phase 3 (Shipped — `riptide-97u.3`, `97u.12`; ongoing in `riptide-pk3`):** Built the zero-dependency Swift 6 companion app ([`ghchinoy/riptide-macos-driver`](https://github.com/ghchinoy/riptide-macos-driver)) using `ScreenCaptureKit` (`SCScreenshotManager`), `AXUIElement`, `CGEvent` + `AXPress` fallback, `doctor`/`setup` TCC diagnostics, and Riptide's fail-fast `permissions_status` pre-flight gate. Multi-app E2E validation, CI/Homebrew distribution, and AX-first/video enhancements are tracked in `riptide-pk3`.

---

## 4. `ENVIRONMENT_DESKTOP` Toolset & macOS Target App Notes

When running with `--driver macos` or `--driver cua`, Riptide configures Gemini Computer Use with `genai.EnvironmentDesktop` and translates normalized `0–1000` window coordinates to physical window points (`windowLeft + (normX / 1000.0) * windowWidth`):

| Action | Arguments | Notes |
| :--- | :--- | :--- |
| `click`, `double_click`, `triple_click`, `middle_click`, `right_click` | `x`, `y` (0–999) | `riptide-macos-driver` raises the target window (`AXFrontmost`/`AXRaise`) and falls back to native `AXPress` if `CGPreflightPostEventAccess()` is missing. |
| `mouse_down`, `mouse_up`, `move` | `x`, `y` (0–999) | Dispatched as `CGEvent` pointer events in global screen coordinates. |
| `drag_and_drop` | `start_x`, `start_y`, `end_x`, `end_y` | Translates start/end points relative to the pinned `capture_id` window bounds. |
| `type` | `text`, `press_enter` | Supports `{{secret:NAME}}` substitution via `SecretStore` with log redaction. |
| `press_key`, `key_down`, `key_up`, `hotkey` | `key` or `keys` | Mapped to macOS virtual keycodes & modifier flags (`cmd`, `shift`, `alt`, `ctrl`). |
| `scroll` | `x`, `y`, `direction`, `magnitude` | Dispatched at the target window coordinate. |
| `wait`, `take_screenshot` | `seconds` (optional) | Triggers wait or fresh `observe_window` snapshot. |

### macOS Validation Targets & Toolkit Quirks
- **AppKit / System Apps (e.g., `Calculator`):** Standard Cocoa controls expose reliable `AXButton`/`AXStaticText` nodes; useful as the baseline smoke target for `doctor` + `riptide run --driver macos --target-app Calculator`.
- **SwiftUI Apps (e.g., `Elvish`):** Standard SwiftUI controls (`Button`, `TextField`, `List`) bridge automatically to `AXUIElement`, while custom canvas/drawn views need explicit `.accessibilityIdentifier(...)` / `.accessibilityLabel(...)` annotations for reliable AX grounding. Target by bundle identifier (e.g., `--target-app com.ghchinoy.elvish`).
- **Flutter macOS Apps (e.g., `Watcher`):** Flutter renders via Skia/Impeller and constructs its macOS accessibility tree lazily via its semantics bridge when an assistive client queries `AXUIElement`. Apps with companion background daemons (e.g., `watcher-daemon`) require starting the daemon alongside the UI process and capturing its logs for unified session diagnostics.
- **macOS TCC Requirements:** Three separate TCC grants apply — **Accessibility** (`AXIsProcessTrusted`), **Post Event** (`CGPreflightPostEventAccess`), and **Screen Recording** (`CGPreflightScreenCaptureAccess`). Always run `riptide-macos-driver doctor` (or `setup`) before unattended runs; Riptide's `MCPDriver` also runs a fail-fast `permissions_status` pre-flight check before Turn 1 so missing TCC never wastes model tokens.
