# ADR: Riptide MCP Exposure & Pluggable Desktop Driver Architecture

- **Status:** Accepted (Spike Implemented for Mode A + Mode B MCP Server)
- **Date:** 2026-12-21
- **Beads Epic:** `riptide-97u` (`riptide-97u.1`, `riptide-97u.2`)
- **SDKs:** `github.com/modelcontextprotocol/go-sdk` (`v1.9.1`), `google.golang.org/genai` (`v1.85.0`)

---

## 1. Context & Problem Statement

Riptide v0.3.0 is a standalone Go CLI harness (`riptide run`, `riptide test`, `riptide webmcp`, `riptide viewer`) focused on headless Chrome and Chrome 159+ WebMCP (`document.modelContext`). Two high-value capabilities are missing:

1. **MCP Server Exposure (`riptide-97u.1`):** Host agent environments such as Google Antigravity (`agy`), Claude Code, Cursor, and Gemini CLI orchestrate local tools over the Model Context Protocol (MCP). Without a native `riptide mcp` server, host agents must shell out to CLI commands and parse stdout instead of receiving typed JSON schemas, structured verdicts, and multimodal `ImageContent` screenshots.
2. **Desktop Application Automation (`riptide-97u.2`):** `google.golang.org/genai` (`v1.85.0`) already exposes `genai.EnvironmentDesktop` (`ENVIRONMENT_DESKTOP`), and [docs/desktop_testing_plan.md](desktop_testing_plan.md) outlined macOS `AXUIElement` + `CGEvent` automation. Meanwhile, external tools such as [`cua-driver`](https://github.com/trycua/cua) demonstrate that an OS driver speaking MCP over `stdio` can provide background ("no-foreground") desktop control across macOS, Windows, and Linux without pulling CGo or Rust into a Go CLI binary.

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

### Recommended Implementation Sequence
1. **Phase 1 (Shipped in this spike — `riptide-97u.1`):** `pkg/mcpserver` + `riptide mcp` (Mode A + Mode B) with `github.com/modelcontextprotocol/go-sdk/mcp` and full in-memory + real Chrome tests.
2. **Phase 2 (`riptide-97u.2` follow-up):** Extract `pkg/computer.Driver` from `computer.go`/`executor.go` with `ChromedpDriver` as the default, wire `--driver chrome|cua|macos`, and add `MCPDriver` client adapter.
3. **Phase 3 (Companion Repo/Subdir):** Build `riptide-macos-driver` Swift companion app (`ScreenCaptureKit` + `AXUIElement` + `CGEvent` over MCP `stdio`) and validate against `Elvish` (SwiftUI) and `Watcher` (Flutter) alongside `cua-driver` benchmarks.
