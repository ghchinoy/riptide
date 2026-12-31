# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and [Common Changelog](https://common-changelog.org/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.5.0] - 2026-12-31

_Major reliability, safety, and MCP productionization release: Shadow-DOM-piercing `select_option` + smooth `drag_and_drop` + multi-keyframe Layer-3 verification, `mcpkit` dual-transport HTTP/OAuth/SEP-2640 MCP server with async progress and Agent Plugins v1.0.0 packaging, `--block-domain` + programmatic CAPTCHA detection, and a full repo health/dependency hygiene pass._

### Added

- **Browser Precision & Layer-3 Multi-Keyframe Verification (`riptide-b3q`, `riptide-qqw.24`–`27`):**
  - Added Shadow-DOM-piercing `select_option` custom skill (`pkg/computer/tools_select.go`) and fixed `handleMouseClick` omitting `SELECT`/`A` from its direct-hit guard so proximity snapping never steals focus to adjacent inputs (`riptide-qqw.25`).
  - Fixed `drag_and_drop` in `pkg/computer/tools_standard.go` to accept Gemini's `start_x`/`start_y`/`end_x`/`end_y` schema (alongside legacy `x`/`y`/`destination_x`/`destination_y` and pair forms) with 8 interpolated `mouseMoved` steps for smooth canvas/SVG pointer-capture drags (`riptide-qqw.26`).
  - Upgraded Layer-3 verification (`VerifyThenStepsWithContext`, `pkg/computer/verify.go`) to inspect up to 4 labeled chronological keyframe screenshots/AXTs (`baseline` → intermediate mutations → `final`) plus Layer 1 CDP `InvariantReport` telemetry, eliminating multi-phase pre-condition false negatives and visual-delta `unverifiable` verdicts (`riptide-qqw.27`; empirical before/after report in `docs/validation/litflow_shootout_improvements.md`).
- **Productionized MCP Server with `mcpkit` (`riptide-9w9`):**
  - Adopted `github.com/ghchinoy/mcpkit` (`v0.3.2`) with stderr-safe `telemetry.MCPTelemetryMiddleware` and `ServerHooks`, preserving clean stdout JSON-RPC hygiene (`riptide-9w9.1`, `riptide-9w9.5`).
  - Embedded Riptide Agent Skills and exposed them via `mcpkit/skills` (SEP-2640) with SHA-256 digests, pagination, and `skill://` resource conformance tests (`riptide-9w9.2`, `riptide-9w9.6`).
  - Added dual-transport HTTP MCP mode (`riptide mcp --http`) via `mcpkit/transport` and `mcpkit/netsec` with SSE fallback, rate limiting, body caps, and Mode B handle guardrails (`riptide-9w9.3`, `riptide-9w9.7`).
  - Added optional OAuth scope-based tool authorization via `mcpkit/authutil.RequireScope` and `TokenVerifier` (`riptide-9w9.4`).
- **Safety Best Practices & Programmatic CAPTCHA Detection (`riptide-69z`, `riptide-dc9`):**
  - Added repeatable `--block-domain` flag (`riptide run` & `riptide test`) and `session.block_domains` config intercepting `navigate` and `go_forward` (via CDP `Page.getNavigationHistory`) with exact, `*.sub.example.com`, and `.example.com` matching (`riptide-69z.5`).
  - Added programmatic CAPTCHA DOM detector (`pkg/computer/captcha.go`) for reCAPTCHA/hCaptcha/Turnstile iframes & widgets, `[data-sitekey]`, robot checkboxes, and unusual-traffic interstitials with fail-closed `EventSafety`/`SafetyHandler` intervention (`riptide-dc9`).
  - Hardened managed Chrome allocator (`managedChromeExecAllocatorOptions`) with `--disable-extensions`, `--disable-background-networking`, `--disable-default-apps`, `--disable-sync`, inline `NoSandbox` rationale, and `README.md` *Deployment & Security* guidance (`riptide-69z.2`).
  - Added non-blocking warn-only `AuditPrompt()` telemetry (`pkg/computer/prompt_audit.go`) and documented the input sanitization assessment in `docs/safety_best_practices_analysis.md` (`riptide-69z.6`).
  - Added 7 dedicated `/safety/*` HTML fixtures (`internal/testfixtures/safety.go`, mounted in `cmd/testserver`) and published empirical `gemini-helium` `safety_decision` coverage in `docs/validation/safety_decision_coverage.md` (`riptide-69z.3`).
- **MCP & Desktop Driver Ergonomics (`riptide-97u`):**
  - Added per-turn MCP progress notifications (`notifications/progress`) and async `riptide_run` session execution (`pkg/mcpserver/run_progress.go`, `riptide-97u.9`).
  - Packaged Riptide as an Agent Plugins v1.0.0 bundle (`.claude-plugin/marketplace.json`, `plugins/riptide/plugin.json`, `plugins/riptide/mcp.json`) shipping 4 core skills (`riptide-browser-driver`, `riptide-desktop-automation`, `riptide-gherkin-bdd`, `riptide-webmcp`) synced with embedded `mcpkit/skills` (`riptide-97u.5`).
  - Added fail-fast macOS TCC `permissions_status` pre-flight gate in `MCPDriver` (`riptide-97u.12`), desktop-specific system instruction, and `EventError` propagation on desktop driver connect/observe failures.
  - Added compact Mode B snapshots (`webmcp_tools_mode`) and documented `browser_act` action schemas (`riptide-97u.10`), plus `agy` MCP install helpers (`make mcp-install-agy`) and CLI-to-MCP recipes (`riptide-97u.8`).

### Fixed

- **Shadow DOM Layout Piercing (`riptide-97u.11`):** Pierced open Shadow DOM trees in `get_page_layout` (`pkg/computer`).
- **Code Health & Dependency Hygiene (`riptide-qqw.23`):** Resolved all 42 `golangci-lint` findings (32 `errcheck`, 10 `staticcheck`), bumped `chromedp` (`v0.24.8 → v0.25.0`), `cdproto` (`v0.162.4 → v0.162.8`), `vite` (`8.4.4 → 8.4.6`), and `@ghchinoy/lustrous-lit` (`0.4.0 → 0.8.1`, passing `lustrous-reviewer` with 0 issues and shrinking JS bundle below 500 kB), set `frontend/package.json` `"private": true`, and updated `.gitignore` for `sessions/` and generated suite outputs.

### Changed

- **Release & Docs Cleanup:** Migrated `.goreleaser.yml` Homebrew cask hook from `post.install` to `post.install_steps` and consolidated superseded desktop plan notes into `docs/mcp_and_driver_adr.md` (`riptide-97u.7`).

## [0.4.0] - 2026-12-21

_Introduces the built-in `riptide mcp` stdio server (Mode A orchestration + Mode B stateful browser/WebMCP driver) and a pluggable `pkg/computer.Driver` architecture supporting desktop applications via `genai.EnvironmentDesktop` (`--driver chrome|cua|macos|mcp`)._

### Added

- **Model Context Protocol (MCP) Server (`riptide mcp`, `riptide-97u.1`, `riptide-97u.4`):**
  - Powered by the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk v1.9.1`) over `stdio` with `--mode full | orchestrator | driver` and stderr log isolation.
  - **Mode A (Orchestration & Inspection):** `riptide_sessions_list`, `riptide_session_get` (including `verification.json` 3-layer verdicts), `riptide_webmcp_list`, `riptide_webmcp_call` (with PNG `ImageContent` and fail-closed `consequentialHint` safety), and `riptide_run` (prompt or Gherkin `.feature`, file/env secret refs, `--video`, `--gif`, invariants, verification).
  - **Mode B (Stateful Browser/WebMCP Driver):** `browser_open`, `browser_observe`, `browser_act` (with `expected_capture_id` staleness guard, Shadow DOM typing, secret substitution + response redaction, and PNG `ImageContent`), and `browser_close`.
  - Added full in-memory + compiled-binary `stdio` subprocess E2E tests (`pkg/mcpserver/e2e_stdio_test.go`), including opt-in live `RIPTIDE_LIVE_WEBMCP=1` verification against `https://webmcp-live.ghc.wtf/`.
- **Pluggable `Driver` Interface & Desktop App Support (`riptide-97u.2`):**
  - Extracted `pkg/computer.Driver` and `ChromedpDriver` (`pkg/computer/driver.go`) alongside `MCPDriver` (`pkg/computer/driver_mcp.go`) with 32 MiB `stdio` frame limits, `0–1000` coordinate denormalization, and `SecretStore` substitution + redaction.
  - Added wire profiles for both the native Swift companion contract (`--driver macos`: `observe_window` / `act_window`) and `trycua/cua-driver` (`--driver cua`: `get_window_state`, `click`, `type_text`, `drag`, `hotkey`, `scroll`), plus custom `--driver-cmd` and `--target-app` flags.
  - Wired `genai.EnvironmentDesktop` into `computer.Run` while keeping Riptide `CGO_ENABLED=0` pure Go and preserving full Session Viewer Timeline/Replay/`--gif` compatibility for desktop runs.
- **MCP Client Setup Docs & Architecture ADR (`riptide-97u.6`):**
  - Added `docs/mcp.md` with verified registration commands and JSON/TOML snippets for Antigravity App/IDE, `agy` CLI, Claude Code, Gemini CLI, Cursor, and Codex, plus `docs/mcp_and_driver_adr.md` and `README.md` quick-start updates.

### Changed

- **Exported Reusable Session & AX Helpers:** Exported `viewer.ListSessions`, `viewer.GetSessionDetail`, and `computer.GetAccessibilityTree` for shared use across the CLI, Session Viewer, and MCP server.

## [0.3.0] - 2026-12-21

_Major release introducing Gherkin behavioral testing (`riptide test` + 3-layer verification), native CDP `--video` MP4 capture, interactive Session Viewer Replay Mode with live WebSocket tailing, and single-binary `//go:embed` packaging (`riptide viewer`)._

### Added

- **Gherkin Behavioral Testing & 3-Layer Verification (`riptide-pi8`, `riptide-mkq.5`, `riptide-74d`):**
  - `pkg/gherkin`: Gherkin `.feature` parser, tag/scenario filtering (`--feature`, `--scenario`, `--tags`), and BDD prompt compiler (`--mode bdd`).
  - **Layer 1 Continuous CDP Invariants (`pkg/computer/invariants.go`, `--invariants`):** Deterministic runtime monitoring for uncaught JS exceptions, console errors, secret leaks, and declarative JS predicates.
  - **Layer 2 Action-Trace & Testserver Assertions (`pkg/results`, `riptide-pi8.9`):** Deterministic post-run validation of tool traces, required/forbidden tools, and offline testserver state.
  - **Layer 3 `Then`-Outcome Verification Oracle (`--verify`):** Structured post-session verdict generation persisted to `verification.json`.
  - **Unified Suite Runner (`riptide test`, `pkg/suite`, `riptide-pi8.6`, `riptide-pi8.10`):** Reusable suite manifest loader with JSON, Markdown, and JUnit XML CI reporters, offline behavioral suite (`suites/behavioral`), and WebMCP live BDD acceptance suite (`suites/webmcp-live`).
  - Accepted Behavioral Testing ADR, behavioral testing guide, CLI reference updates, and Post 06 refresh (`riptide-pi8.5`, `riptide-pi8.7`).
- **Native CDP `--video` Session Capture (`riptide-qqw.21`):**
  - Added `--video` flag on `riptide run` (and `session.video` config key) streaming Chrome DevTools Protocol `Page.startScreencast` JPEG frames into `ffmpeg` (`libx264`, `yuv420p`, `-fps_mode vfr`, `+faststart`) to record `sessions/<id>/session.mp4` with zero Playwright or Node runtime dependency.
- **Single-Binary Embedded Session Viewer (`riptide-qqw.17`):**
  - Embedded compiled `frontend/dist` assets into the Go binary via `frontend/embed.go` (`//go:embed all:dist`) with on-disk `frontend/dist` precedence for local Vite dev and a tracked `.gitkeep` CI placeholder.
  - Promoted `riptide viewer` (keeping `riptide serve` as an alias) honoring `--sessions-dir` and `--port`, and updated `.github/workflows/release.yml` to build and test the frontend before GoReleaser so `brew install ghchinoy/tap/riptide` ships a working Session Viewer from any directory.
- **Interactive Replay Mode & Live Session Viewer Tail (`riptide-qqw.13`, `riptide-qqw.16`, `riptide-qqw.18`, `riptide-qqw.19`, `riptide-qqw.20`):**
  - Added `<session-replay>` with `Timeline | Replay` mode switching, synchronized turn scrubber, cumulative token/latency progress bars, GIF/MP4 playback stage, and `<lustrous-video-lightbox>`.
  - Added `pkg/viewer/watcher.go` disk-watching WebSocket stream (`/api/v1/sessions/stream` + `session_snapshot`) for zero-refresh live tailing of standalone CLI and benchmark runs.
  - Added Riptide SVG/ICO favicon and `localStorage`-persisted sidebar collapse state.

### Changed

- **Lustrous Lit `v0.4.0` (`riptide-qqw.18`):** Upgraded Session Viewer to `@ghchinoy/lustrous-lit@^0.4.0` with tree-shaken `frontend/src/icons.ts` icon registration.
- **README & Release Docs:** Added Homebrew tap installation (`brew install ghchinoy/tap/riptide`), GitHub Releases, WebMCP, and session secrets quick-start guidance.

### Fixed

- **Large Multi-Turn Session Log Parsing (`riptide-qqw.22`):** Raised `bufio.Scanner` max buffer in `pkg/results/parser.go` to 10 MiB (`results.MaxLogLineBytes` / `results.NewLogScanner`), wired into `cmd/sessions.go`, and fixed status matching so long 25–32 turn sessions with >300 KiB `[raw]` lines parse without `bufio.ErrTooLong`.
- **Session Viewer Header Layout:** Fixed `Timeline | Replay` and telemetry segmented controls from shrinking or overlapping on narrow viewports.

## [0.2.2] - 2026-12-20

_Publishes Homebrew Cask (`brew install ghchinoy/tap/riptide`) alongside cross-platform GitHub Release binaries._

### Fixed

- **Homebrew Cask Token Template:** Use strict `{{ .Env.HOMEBREW_TAP_GITHUB_TOKEN }}` syntax required by GoReleaser v2.20+ for publishing `Casks/riptide.rb` to `ghchinoy/homebrew-tap`.

## [0.2.1] - 2026-12-20

_Release pipeline & CI fix publishing downloadable cross-platform binaries and Homebrew Cask metadata._

### Fixed

- **Ubuntu 24.04 CI Chrome Sandbox:** Added `chromedp.NoSandbox` to legacy Chrome integration tests (`TestExecutor_Integration`, `TestStatusReporting`, `TestScrollMagnitude`, `TestGemini35Tools_Integration`) so GitHub Actions `ubuntu-latest` CI and Release workflows pass cleanly.
- **Reproducible GoReleaser & Homebrew Cask Publishing:** Added `-trimpath`, `SOURCE_DATE_EPOCH`, macOS quarantine `postflight` hook for `ghchinoy/homebrew-tap` (`Casks/riptide.rb`), and `RELEASE_TOKEN` / `HOMEBREW_TAP_GITHUB_TOKEN` support in `.github/workflows/release.yml`.

## [0.2.0] - 2026-12-20

_Major harness release introducing Chrome 159+ WebMCP hybrid execution, Gemini Helium default model support, session-scoped secret injection with automatic log redaction, and the modernized Lustrous Lit Session Viewer._

### Added

- **WebMCP-Aware Browser Agent Harness (`riptide-ubz`):**
  - Automatic detection of Chrome 159+ `document.modelContext` (with `navigator.modelContext` fallback), `Permissions-Policy: tools=(self)`, and CDP `Page.getOriginTrials` (`WebMCP`) diagnostics.
  - Tool discovery (`getTools()` with `waitForToolsUntil`, `outputSchema`, safety `annotations`, and `toolchange`/`toolactivated`/`toolcancel` tracking) and Chrome 159+ `executeTool(toolObj, argsObj)` dispatch with legacy Chrome 154 stringified-args fallback.
  - Fail-closed pre-execution safety gate for `annotations.consequentialHint` tools (overridable with `--allow-consequential-webmcp`), indirect prompt-injection wrapping for `annotations.untrustedContentHint` outputs, and hidden-by-default `annotations.debugging` filtering (`--webmcp-include-debugging`).
  - Hybrid observation loop auto-injecting WebMCP tool manifests alongside screenshots/AXTree, plus standalone `riptide webmcp` CLI inspection/execution and `riptide targets --webmcp` tab badges.
  - Deterministic offline `/webmcp` and `/webmcp-legacy154` fixtures in `cmd/testserver` + `internal/testfixtures`, opt-in live Chrome 159+ test (`RIPTIDE_LIVE_WEBMCP=1`), and Scenario 5 documentation in `docs/test_scenarios.md`.
- **Session Secrets & Automatic Log Redaction (`riptide-2vn.2`):**
  - Repeatable `--secret NAME=VALUE`, `--secret-file NAME=/path`, and `--secret-env NAME=ENV_VAR` flags on `riptide run`.
  - Last-millisecond `{{secret:NAME}}` executor-side substitution in `Execute` so raw credentials never enter Vertex AI prompts or model history, paired with a defense-in-depth `SecretRedactor` scrubbing stdout, TUI, WebSocket, `session.log`, URLs, and `[raw]` JSON payloads.
- **Lustrous Lit Session Viewer & Component Tests (`riptide-qqw.11`, `riptide-4fi.8`, `riptide-qqw.12`):**
  - Replaced `@material/web` with zero-CDN `@ghchinoy/lustrous-lit` (strict CSP, WCAG 2.1 AA, self-hosted Google Sans Flex/Code fonts, light/dark/system theme switcher, collapsible sidebar with search and `All / Live / WebMCP / Alerts` filters, native top-layer `<lustrous-photo-lightbox>`, and `<lustrous-side-panel>` Telemetry Inspector).
  - Enriched `pkg/viewer` log parsing to surface model name, per-turn & session token usage, model latency, multi-action tool calls, full multi-line `[thinking]` blocks, WebMCP events, and safety/injection/loop alerts.
  - Added Vitest 5 + Happy DOM frontend component test suite (`frontend/src/**/*.test.ts`) wired into GitHub Actions CI.
- **Reusable Multi-Model Benchmark Framework (`suites/`, `riptide-kfz.5`):**
  - Added `suites/runner` and `suites/kfz5-models` validating `gemini-helium`, `gemini-4-neon`, `gemini-4-carbon`, and `gemini-3.8-flash` (16/16 pass rate across all 4 models).
- **Remote Browser Attachment & Thinking Controls:**
  - `--attach <cdp-url>`, `--tab-id`, `--tab-url-match` flags and `riptide targets --cdp-url <url>` subcommand for attaching to running Chrome instances via CDP.
  - `--model`, `--thinking-level`, and `--thinking-budget` flags (plus `model.name`, `model.thinking_level`, `model.thinking_budget` config keys) and automatic `ThinkingLevel` selection for current Gemini models.
- **Harness Efficiency & Safety Foundations (`riptide-hyt`, `riptide-69z`):**
  - Per-action settle timings, conditional AXTree capture, loop/thrash detection with synthetic recovery prompts, opt-in `--debug-screenshots`, expanded RULE 1/2 `SystemInstruction` categories, and `EnablePromptInjectionDetection` auto-termination (`EventPromptInjection`).
- **CI/CD & Release Automation (`riptide-qqw.9`):**
  - Added `.github/workflows/ci.yml`, `.github/workflows/release.yml`, and `.goreleaser.yml` for cross-platform `darwin`/`linux` (`amd64`/`arm64`) releases.

### Changed

- **Default Model (`riptide-kfz.5`, `riptide-qqw.10`):** Migrated default model from deprecated `gemini-3.5-flash` to `gemini-helium`, refreshed README with evergreen Gemini naming and `docs/interaction_infographic_v4.webp`, and preserved `docs/blog/` as an archive.
- **Browser Engine (`riptide-qqw.6`):** Migrated `chromedp` from `v0.16.0` to `v0.24.8` (`cdproto v0.162.4`) and dropped `github.com/gobwas/ws`.
- **Toolchain & Dependencies:** Upgraded Go to `1.27.5`, `google.golang.org/genai` to `v1.69.0`, Vite to `8.4.4`, and TypeScript to `7.1.2`.
- **`computer.Run()` API:** Consolidated positional execution parameters into `computer.RunOptions`.

### Fixed

- **Shadow DOM Typing:** Fixed `handleType` walking `shadowRoot.activeElement` (with native prototype value setter, composed `InputEvent`/`change` events, `clear_before_typing`, `press_enter`, and `chromedp.KeyEvent` fallback) so typing into Lit/Web Component inputs works reliably.
- **Multi-Tool Vertex AI 400 Parity:** Batched all `FunctionResponse` parts from multi-call model turns into a single pure `Role: "user"` turn followed by a separate contextual-text turn (`buildTurnResponseContents`), preserving `FunctionCall.ID`.
- **1280×1024 Viewport Coordinate Drift (`riptide-kfz.5`):** Enforced `chromedp.EmulateViewport(1280, 1024)` for managed browsers (and dynamic `window.innerWidth`/`innerHeight` for attached tabs), eliminating vertical click drift caused by Chrome window chrome.
- **ThinkingConfig Compatibility:** Automatically mapped current Gemini models (`gemini-helium`, `gemini-4-*`, `gemini-3.8-*`) to `ThinkingLevel` instead of sending unsupported numeric `ThinkingBudget`.
- **Session Viewer Log Truncation & Live Turns:** Raised `pkg/viewer` `bufio.Scanner` buffer to 10 MiB to prevent silent truncation on large raw history lines, and fixed live WebSocket rendering of in-flight turns.
- **CLI Lifecycle Hardening (`riptide-qqw.8`):** Replaced `os.Exit` calls in subcommand handlers with clean error returns and context cancellation.

### Security

- **Zero Known CVEs:** Patched all Go and Node.js dependency vulnerabilities (`govulncheck`: 0 call-graph/package/module findings; `npm audit`: 0 vulnerabilities).
- **Strict CSP Frontend:** Eliminated external CDN font/icon loads and inline `style="..."` attributes in the Session Viewer (`lustrous-reviewer`: 0 findings).

---

## Legacy History

_The entries below predate structured versioning and use the original date/issue format._

### 2026-01-11

#### Added
- Tool Registry pattern in Executor — all tools registered via `RegisterTool` / `RegisterCustomSkill` for runtime lookup and hallucination detection (riptide-b19.1)
- Robust `testserver` for integration testing the executor against a controlled local HTTP server without internet access (riptide-b19.2)
- `.env` configuration loading with XDG-aware fallback (riptide-cvd)

#### Changed
- Unified build and test workflow via `Makefile` (riptide-b19.2)
- Frontend build cleanup and TypeScript configuration fixes (riptide-b19.3)

### 2026-01-14

#### Added
- Accessibility Tree (AXTree) augmentation — simplified Chrome accessibility tree injected alongside screenshots for semantic grounding (`-axt` flag) (riptide-b19)
- Transparent User Agent mode: Riptide appends `(Riptide; +https://github.com/ghchinoy/riptide)` to the UA by default; configurable or suppressible (riptide-igu)
- TUI theme system with `--high-contrast` mode (riptide-9dy)
- XDG configuration conventions (`~/.config/riptide/.env` fallback) (riptide-b19)
- Per-session directory structure: logs and screenshots organised under `sessions/<uuid>/` (riptide-9z0)
- `-quit-on-exit` flag and `-prompt` made mandatory (riptide-b19)
- Session end state reporting: distinguishes "Goal Achieved", "Max Turns Reached", and error exits (riptide-b19)

#### Changed
- `pkg/computer` modularised: tool handlers split into `tools_standard.go` and `tools_augmented.go` (riptide-b19)

### 2026-03-12

#### Added
- Session Viewer packaged as `pkg/viewer` with `--serve` flag on the main binary (riptide-anw)
- WebSocket broadcast hub for live turn-by-turn streaming to the Session Viewer UI (riptide-anw)
- Image lightbox and debug log panel in the Lit frontend (riptide-anw)
- Complete native Computer Use toolset: `right_click`, `middle_click`, `double_click`, `left_click_drag`, `cursor_position`, `hover`, `go_back`, `wait` (riptide-b19)
- Hallucination loop defence: alias mapper (`scroll_down` → `scroll`) and safe rejection that pops the offending history entry and injects a correction prompt to prevent Vertex AI 400 errors (riptide-b19)
- Test suite expanded: TUI state transition tests, session viewer HTTP handler tests, `utils` tests, and full executor integration tests for all mouse button types and cursor tracking

#### Fixed
- Session Viewer: `log.Printf` calls inside `pkg/viewer` were polluting the active `session.log`; replaced with structured writer
- Session Viewer: SPA trailing-slash bug causing directory listing; strict 404 fallthrough for directory paths fixed
- Session Viewer: log and raw event parsing corrected; terminal status events now correctly extracted
- `computer.Run`: guaranteed emission of `Session Finished.` event on all exit paths, including errors
- `cursor_position`: properly tracks and returns last known coordinates via JS injection

### 2026-03-14

#### Added
- Lit frontend WebSocket integration: live turn cards update in real time as `thinking`, `action`, and `status` events arrive

#### Fixed
- Session Viewer: JSON payloads logged and parsed correctly by the web viewer
- Session log bloat: base64 image data truncated in on-disk JSON logs

### 2026-06-07

#### Fixed
- Indentation formatting in `computer.go`

### 2026-06-25

_See the [Unreleased] section above for the full Gemini 3.5 Flash upgrade landed on this date._

[Unreleased]: https://github.com/ghchinoy/riptide/compare/v0.5.0...HEAD
[0.5.0]: https://github.com/ghchinoy/riptide/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/ghchinoy/riptide/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/ghchinoy/riptide/compare/v0.2.2...v0.3.0
[0.2.2]: https://github.com/ghchinoy/riptide/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/ghchinoy/riptide/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/ghchinoy/riptide/compare/v0.1.0...v0.2.0
