# Riptide: A Gemini Agent Harness in Go

*The scaffolding that connects Gemini's built-in computer use to a real browser — so agents can see, reason, and act on the web.*

![System Architecture](docs/interaction_infographic_v4.webp)

## Overview

**Riptide** is a Go implementation of an **agent harness** for **Gemini** with its built-in computer use tool (defaulting to `gemini-helium`).

An agent harness is the software scaffolding around a foundation model: it determines which tools are exposed to the model, manages the observation–reason–act loop, handles context and state across turns, executes actions in the environment, and enforces safety policies. Riptide does all of this specifically for browser-based computer use — bridging Gemini's vision and reasoning to a real headless Chrome instance via `chromedp`.

While usable out-of-the-box as a general-purpose web agent, it is designed to be the **basis for specialized harnesses**:
*   **Visual QA Testers:** Agents that explore web apps and report visual bugs.
*   **Smart Scrapers:** Extract data from complex, Single-Page Applications (SPAs) where traditional scrapers fail.
*   **Workflow Automation:** Automate repetitive admin tasks, form filling, or "click-ops" workflows.
*   **Screenshot Services:** Intelligent capture tools that navigate to specific states before taking a picture.

## How It Works

The harness implements a continuous **Observe-Reason-Act** loop. Each turn, the harness is responsible for assembling the observation (screenshot + accessibility tree), managing context (history pruning), dispatching the model call, executing the returned action, and deciding when to stop.

1.  **Observe:** `chromedp` (Headless Chrome) renders the page and captures a screenshot. The Chrome Accessibility Tree is injected alongside it for semantic grounding.
2.  **Reason:** **Gemini (Vertex AI)** analyzes the observation with a `SystemInstruction`-defined agent persona. Internal chain-of-thought reasoning (`ThinkingConfig` / `ThinkingLevel`) improves multi-step planning on complex tasks.
3.  **Act:** The `Executor` translates the model's `FunctionCall` into low-level browser events (`MouseClickXY`, `KeyEvent`, `Scroll`), with heuristics like Euclidean Aim Assist to compensate for coordinate imprecision.
4.  **Loop:** The action result and a fresh screenshot are returned to the model as a `FunctionResponse`, driving the next turn. The harness prunes old screenshots to stay within the context window and auto-terminates on prompt injection detection.

## Prerequisites

*   **Go 1.27+**
*   **Google Cloud Project** with Vertex AI API enabled.
*   **Gemini** Computer Use access via Vertex AI (default: `gemini-helium`; also validated with `gemini-4-neon`, `gemini-4-carbon`, and `gemini-3.8-flash` on the `global` endpoint).
*   **Chrome/Chromium** installed (for `chromedp`).
*   **FFmpeg** (optional, for generating session GIFs).

### Configuration & Environment
Riptide looks for configuration (environment variables) in the following order:
1.  **Actual Environment Variables** already set in your shell.
2.  **Local `.env` file** in the current working directory.
3.  **XDG Config:** `$XDG_CONFIG_HOME/riptide/.env` or `~/.config/riptide/.env`.

**Required Variables:**
```bash
GOOGLE_CLOUD_PROJECT="your-project-id"
GOOGLE_CLOUD_LOCATION="global"
```

## Installation

### Homebrew (macOS & Linux)
```bash
brew install ghchinoy/tap/riptide
```
*(Or tap first: `brew tap ghchinoy/tap && brew install riptide`)*

### Prebuilt Binaries (GitHub Releases)
Download the latest `darwin` or `linux` (`arm64` / `amd64`) tarball and `checksums.txt` from [GitHub Releases](https://github.com/ghchinoy/riptide/releases/latest), or run the install script:
```bash
curl -fsSL https://raw.githubusercontent.com/ghchinoy/riptide/main/scripts/install.sh | sh
```

### Build from Source
```bash
git clone https://github.com/ghchinoy/riptide.git
cd riptide
make build-agent
./bin/riptide --version
```

## Quick Start

### 1. General Assistant (TUI & Headless)
Run the agent with a natural language prompt. By default, `--tui=true` launches a rich **Terminal UI** for real-time monitoring; pass `--tui=false` (or `RIPTIDE_NO_TUI=1`) for stdout logging in non-interactive environments.

```bash
riptide run --prompt "Go to https://google.com and search for 'Gemini Computer Use Go SDK'" --tui
```

```bash
riptide run --prompt "Go to https://google.com and search for 'Gemini Computer Use Go SDK'" --tui=false
```

### 2. WebMCP & Session Secrets
Riptide automatically discovers and executes Chrome 159+ WebMCP page tools (`document.modelContext`) alongside visual screenshots, and supports passing credentials safely via `--secret`, `--secret-file`, or `--secret-env` (using `{{secret:NAME}}` placeholders so raw secrets never enter Vertex AI prompts or session logs):

```bash
# Inspect WebMCP tools on any page without an LLM call
riptide webmcp --url https://webmcp-live.ghc.wtf/

# Hybrid Computer Use + WebMCP run with a file-backed secret
riptide run \
  --secret-file API_KEY=~/keys/api.txt \
  --prompt "Go to https://webmcp-live.ghc.wtf/, enter {{secret:API_KEY}} and click Save key, then inspect the board."
```

### 3. Visual Debugging (GIF & Native CDP Video)
Use `--gif` for a turn-by-turn animated GIF or `--video` for a continuous H.264 MP4 recorded via Chrome DevTools Protocol `Page.startScreencast` + `ffmpeg`.

```bash
riptide run --prompt "..." --gif --video
```
*Output:* `sessions/<session-uuid>/session.gif` and `sessions/<session-uuid>/session.mp4`

### 4. Single-Binary Session Viewer
Browse your session history, watch live runs over WebSocket, step through Interactive Replay Mode (screenshots, GIF, MP4 lightbox), and inspect model/token/latency telemetry, WebMCP events, and safety alerts in the embedded Lustrous Lit web UI.

```bash
# Works from any directory (frontend/dist is embedded via //go:embed)
riptide viewer --sessions-dir ./sessions
```
*Access:* **`http://localhost:8083`**

### 5. MCP Server (`riptide mcp`) & Desktop Drivers
Expose Riptide as a local `stdio` Model Context Protocol (MCP) server for Antigravity, `agy` CLI, Claude Code, Gemini CLI, Cursor, or Codex — supporting both high-level orchestration (`riptide_run`, `riptide_webmcp_*`, `riptide_sessions_*`) and low-level stateful browser/WebMCP control (`browser_open`, `browser_observe`, `browser_act`, `browser_close`):

```bash
# Register with Antigravity CLI (agy) — from PATH or directly from a source build
agy mcp add riptide "$(command -v riptide)" mcp
# Or from a source checkout (builds bin/riptide and registers ~/.gemini/config/mcp_config.json):
make mcp-install-agy

# Or register with Claude Code / Gemini CLI
claude mcp add --transport stdio --scope user riptide -- "$(command -v riptide)" mcp
gemini mcp add riptide "$(command -v riptide)" mcp
```

For full client JSON/TOML configs, `--mode full|orchestrator|driver` options, and security guidelines, see the [MCP Server Setup Guide](docs/mcp.md).

Riptide also supports pluggable desktop drivers via `genai.EnvironmentDesktop` (`--driver chrome | cua | macos | mcp`, `--driver-cmd`, `--target-app`) — see [docs/mcp_and_driver_adr.md](docs/mcp_and_driver_adr.md).

### 6. Controlled Testing
The project includes a `testserver` to validate agent behavior against a controlled environment (no internet required).

```bash
# Start the local test bench
go run ./cmd/testserver &

# Dispatch the agent
riptide run --prompt "Go to http://localhost:8080, enter 'Agent Smith' as the name, and click Submit." --gif
```

## Behavioral Testing (Gherkin + 3-Layer Verification)

Riptide executes Gherkin `.feature` scenarios natively (via official pure-Go Cucumber parsing and Pickle expansion) and grades runs with a **3-layer verification oracle**:

- **Layer 1 (Continuous CDP Invariants):** Monitors every turn for uncaught JS exceptions, console errors, secret leaks, and optional declarative `always`/`eventually` JS predicates (`--invariants`).
- **Layer 2 (Deterministic Action-Trace Assertions):** Validates outcomes, required/forbidden tools (including `webmcp_execute_tool:<name>`), clicks, and typed text from `session.log` and testserver ground truth.
- **Layer 3 (Read-Only Structured `Then` Verification):** Runs a final zero-tool JSON verification turn against the screenshot, Accessibility Tree, URL, and action summary, assigning `pass`, `fail`, or `unverifiable` per `Then` step (`--verify`) and persisting `sessions/<uuid>/verification.json`.

### Single Scenario (`riptide run --feature`)

```bash
# Run a single scenario filtered by tag or scenario name (defaults to --mode bdd, --invariants, --verify)
riptide run --feature suites/webmcp-live/webmcp-studio.feature --tags "@safety"

riptide run --feature suites/webmcp-live/webmcp-studio.feature \
  --scenario "Full WebMCP tool matrix" \
  --secret-env GEMINI_API_KEY \
  --allow-consequential-webmcp \
  --max-turns 32
```

### Test Suites & CI (`riptide test`)

```bash
# Preview the expanded matrix without GCP credentials or launching Chrome
riptide test suites/behavioral/suite.json --dry-run

# Run an offline behavioral suite and emit JSON, Markdown, and JUnit XML reports
riptide test suites/behavioral/suite.json \
  --format json,markdown,junit \
  --output reports/behavioral

# Run a tag-filtered subset of a .feature file, directory, or suite.json manifest
riptide test suites/webmcp-live/suite.json --tags "@offline-capable"
riptide test suites/webmcp-live/suite.json --tags "@live-api" --secret-env GEMINI_API_KEY
```

See the [Behavioral Testing Guide](docs/behavioral_testing.md) for Gherkin authoring, full `riptide test` flags, CI exit codes, and standalone Bombadil fuzzing, or inspect the shipped reference suites in [`suites/behavioral/`](suites/behavioral/README.md) and [`suites/webmcp-live/`](suites/webmcp-live/README.md).

## Supported Actions

Riptide implements **100% of the standard Gemini Computer Use toolset**, augmented with advanced heuristics for reliability and Custom Skills for deeper programmatic context.

For a comprehensive matrix of every tool, alias, and capability, see the [Riptide Tools & Skill Reference](docs/tools_reference.md).

| Action Type | Examples | Description |
| :--- | :--- | :--- |
| **Native Clicks** | `left_click`, `right_click`, `double_click` | Translates normalized model coordinates into physical CDP interactions. Employs **Euclidean Aim Assist** to snap to the nearest interactive element. |
| **Native Motions**| `scroll`, `left_click_drag`, `mouse_move` | Performs complex spatial interactions for sliders, canvas elements, and navigation. |
| **Native Inputs** | `type`, `key` | Injects text and keyboard commands. Uses **Smart JS Focus** to ensure the target input is ready. |
| **Custom Skills** | `get_page_layout`, `get_accessibility_tree`| Riptide-specific capabilities injected via a **Hybrid Tool Schema**. Gives the agent deterministic, programmable ways to interrogate the browser state. |
| **Alias Patches** | `search`, `scroll_down` | Internal interceptors that catch and map common model hallucinations (e.g. `scroll_down` -> `scroll(direction='down')`) to prevent API validation crashes. |

## Configuration Flags

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--prompt` / `-p` | (none) | Task instruction for `riptide run` (mutually exclusive with `--feature`; one required). |
| `--feature` | (none) | Path to a Gherkin `.feature` file to execute a single scenario from (mutually exclusive with `--prompt`). |
| `--scenario` | (none) | Case-insensitive scenario name filter when using `--feature`. |
| `--tags` | (none) | Cucumber tag expression filter (e.g. `@offline-capable`, `not @live-api`) for `--feature` or `riptide test`. |
| `--mode` | `default` (`bdd` with `--feature`) | Operation mode: `default`, `audit`, or `bdd`. |
| `--invariants` | `false` (`true` with `--feature`) | Enable Layer 1 continuous CDP invariants (`--invariants=false` disables). |
| `--verify` | `true` | Enable Layer 3 read-only `Then` step verification for `--feature` and `riptide test`. |
| `--tui` | `true` | Use the interactive Terminal UI. |
| `--quit-on-exit` | `false` | Automatically exit the TUI when the session finishes. |
| `--gif` | `false` | Generate a `session.gif` replay of the run. |
| `--max-turns` | `20` | Hard limit on the number of turns to prevent runaway costs. |
| `--max-screenshots` | `3` | Number of recent screenshots to keep in history context. Lower values save tokens. |
| `--high-contrast` | `false` | Use a high-contrast theme for the TUI (improves accessibility). |
| `--user-agent` | (Chrome/macOS) | Custom User Agent string to use for the browser session. |
| `--transparent-ua` | `true` | Append Riptide identification to the User Agent (polite mode). |
| `--axt` | `true` | Capture and inject the Accessibility Tree (AXTree) for semantic reasoning. |
| `--webmcp` | `true` | Enable automatic WebMCP tool discovery and execution. |
| `--allow-consequential-webmcp` | `false` | Auto-approve WebMCP tools with `annotations.consequentialHint` (default: require confirmation / fail closed in CI). |
| `--secret` / `--secret-file` / `--secret-env` | `[]` | Repeatable BYOK session secrets referenced as `{{secret:NAME}}` without exposing raw values to Vertex AI or logs. |
| `--model` | `gemini-helium` | Gemini model to use for computer use. Overrides `model.name` for this run (`gemini-helium`, `gemini-4-neon`, `gemini-4-carbon`, `gemini-3.8-flash`). |
| `--thinking-level` / `--thinking-budget` | `LOW` / `0` | Internal reasoning level (`MINIMAL\|LOW\|MEDIUM\|HIGH\|XHIGH`) or token budget (mutually exclusive). |
| `--attach` | (none) | CDP URL of a running Chrome instance to attach to (e.g. `http://localhost:9222`). |
| `--tab-id` | (none) | Target ID of a specific open tab to attach to (requires `--attach`). |
| `--tab-url-match` | (none) | Substring match to select an open tab by URL (requires `--attach`). |

For `riptide test` suite flags (`--scenarios`, `--models`, `--thinking-levels`, `--format`, `--output`, `--json-out`, `--markdown-out`, `--junit-out`, `--dry-run`), see the [Behavioral Testing Guide](docs/behavioral_testing.md).

Both the model name, thinking budget, and attach settings can also be set persistently via `~/.config/riptide/config.yaml` (`model.name`, `model.thinking_budget`, `browser.attach_url`) or `riptide config set browser.attach_url <url>`.

## Attaching to an Existing Browser

Riptide can attach to an existing Chrome browser instance rather than spawning a fresh headless instance.

> **Important (macOS/Linux):** If you already have your normal Chrome running, Chrome won't start a second debugging port under your default profile. You must specify a separate `--user-data-dir` to force Chrome to start an independent debugging process.

**macOS:**
```bash
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --remote-debugging-port=9222 \
  --user-data-dir="$HOME/.riptide-chrome-profile" \
  --no-first-run --no-default-browser-check
```

**Linux:**
```bash
google-chrome \
  --remote-debugging-port=9222 \
  --user-data-dir="$HOME/.riptide-chrome-profile" \
  --no-first-run --no-default-browser-check
```

Verify that the DevTools endpoint is listening:

```bash
curl http://localhost:9222/json/version
```

Use `riptide targets` to discover open tabs and windows:

```bash
riptide targets --cdp-url http://localhost:9222
```

Then attach Riptide to a specific tab by Target ID or URL substring:

```bash
# Attach to a tab matching a URL substring (opens no new tab)
riptide run --attach http://localhost:9222 --tab-url-match example.com --prompt "Click the login button"

# Attach to a specific tab by Target ID
riptide run --attach http://localhost:9222 --tab-id 5B01F29C... --prompt "..."

# Attach and open a new tab in the remote browser
riptide run --attach http://localhost:9222 --prompt "Go to google.com"
```

*Profile note*: Using a dedicated `--user-data-dir` starts a fresh, isolated Chrome profile (no saved cookies or logins). If you want the agent to operate on an existing logged-in session, launch Chrome using that profile directory — but do not run two Chrome instances against the exact same profile directory simultaneously to avoid state corruption.

*Security note*: CDP exposes complete browser control over the specified debugging port. Restrict remote debugging ports to loopback interfaces (`127.0.0.1`) or secure isolated network namespaces.

## Deployment & Security

Riptide's managed Chrome sessions disable Chrome's internal renderer sandbox (`--no-sandbox`) for portability across standard headless Docker, Cloud Run, and CI containers (which typically lack `CAP_SYS_ADMIN` / unprivileged user namespaces) and apply browser hardening flags (`--disable-extensions`, `--disable-background-networking`, `--disable-default-apps`, `--disable-sync`). Because `--no-sandbox` relaxes renderer-to-OS isolation, apply OS-level compensating controls in production and CI:

- **Run inside an isolated container or VM:** Run Riptide as a **non-root** user inside a Docker/OCI container with a restrictive `seccomp` profile, minimal capabilities, and an ephemeral filesystem (see [Runtime Isolation](docs/runtime_isolation.md) for container, Apple Container, Cloud Run Jobs, and GKE Agent Sandbox guidance).
- **Never point Riptide at your primary personal browser profile:** Running an autonomous browser agent against a profile holding personal cookies, saved passwords, or active banking/email sessions exposes those credentials to untrusted web pages and indirect prompt injection. Always use Riptide's ephemeral managed profile or a dedicated `--user-data-dir`.
- **Use session secrets (`--secret-file` / `--secret-env`):** Keep API keys and credentials out of prompts, Vertex AI payloads, and `session.log` by referencing `{{secret:NAME}}` placeholders.
- **Enforce domain blocklists (`--block-domain`):** Intercept `navigate` and `go_forward` actions before Chrome leaves the current page:
  ```bash
  riptide run --block-domain evil.example.com --block-domain "*.ads.example.com" --prompt "..."
  ```
  You can also persist default blocked domains under `session.block_domains` in `~/.config/riptide/config.yaml`.
- **Fail-closed safety confirmations:** When `safety_decision: require_confirmation` fires with no interactive `SafetyHandler` (headless/CI mode), Riptide terminates rather than auto-approving. See [Safety Best Practices Analysis](docs/safety_best_practices_analysis.md) for the full audit.

## Testing Scenarios
We have documented several test scenarios to validate advanced capabilities like Drag & Drop, Hover, and long-session pruning.
See [Test Scenarios](docs/test_scenarios.md) for details.

## Building Custom Tools

This repository is structured to be extended.

*   **`pkg/computer/computer.go`**: The "Brain". Controls prompt engineering, system instructions, ThinkingConfig, history management, and the prompt injection auto-detection logic.
*   **`pkg/computer/executor.go`**: The "Hands". Extend this to support custom tools (e.g., `extract_data`, `save_file`) that the model can call.
*   **`main.go`**: The "Interface". Wrap this logic into a CLI, HTTP API, or gRPC service for your specific use case.

## Artifacts & Outputs
All run data is organized by **Session UUID** in the configured sessions directory (default `sessions/`):
*   `sessions/<uuid>/session.log`: The full interaction log.
*   `sessions/<uuid>/verification.json`: Layer 1 continuous CDP invariant report and Layer 3 structured `Then` step verdicts (secret-redacted, written when `--invariants` or `--verify` is active).
*   `sessions/<uuid>/session.gif`: A full video replay of the task (if enabled).
*   `sessions/<uuid>/screenshots/`:
    *   `turn_N_post.png`: Snapshots taken immediately after every action.
    *   `turn_N_full.png`: Full-page snapshots for debugging.

## Architecture

Riptide is structured around the six runtime responsibilities of an agent harness:

| Harness Responsibility | Riptide Implementation |
| :--- | :--- |
| **Observation** | `chromedp.CaptureScreenshot` + Accessibility Tree injection |
| **Context** | Sliding screenshot window (`pruneOldScreenshots`), full text history retained |
| **Control** | `computer.Run` loop — turn limit, hallucination interception, injection detection |
| **Action** | `Executor` — coordinate denormalization, Aim Assist, CDP dispatch |
| **State** | `chromedp` browser context — cookies, local storage, session persistence |
| **Verification** | Post-action screenshot, DOM content log, `IsToolKnown` guard |

**Core dependencies:**
*   `google.golang.org/genai` v1.85.0: Official Go SDK for Gemini (Vertex AI backend).
*   `github.com/chromedp/chromedp`: High-performance Chrome DevTools Protocol client.

## Documentation
*   [Documentation Index](docs/README.md): Full guide, ADR, validation, and blog index.
*   [Behavioral Testing Guide](docs/behavioral_testing.md): Authoring Gherkin `.feature` files, 3-layer verification oracle, CI suite runs, and standalone Bombadil fuzzing.
*   [Behavioral Testing ADR](docs/behavioral_testing_adr.md): Architectural decision record for Gherkin BDD vs. Bombadil LTL.
*   [Architectural Concepts](docs/concepts.md): Deep dive into the "Browser OS" model.
*   [Lessons Learned](docs/lessons_learned.md): Solutions for coordinate drift and focus issues.


## License

Apache 2.0; see [`LICENSE`](LICENSE) for details.


# Disclaimer

This project is not an official Google project. It is not supported by
Google and Google specifically disclaims all warranties as to its quality,
merchantability, or fitness for a particular purpose.