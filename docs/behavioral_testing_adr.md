# ADR: Behavioral Test Execution in Riptide (Gherkin BDD vs. Bombadil LTL)

**Status:** Implemented (`riptide-pi8`)
**Date:** 2026-12-20
**Epic:** `riptide-pi8` — Behavioral Test Execution (Gherkin / Bombadil — Single & Suite)
**Reference Fixtures:** `cmd/testserver`, `~/projects/webmcp-live/tests/agent-scenarios/` (`riptide-74d`)

---

## 1. Context

Riptide has evolved from a single-prompt browser agent prototype into a structured Go harness with:
- A Cobra/Viper CLI (`cmd/run.go`, `cmd/bench.go`, `cmd/sessions.go`) supporting `--attach` (CDP), `--axt`, `--webmcp`, `--secret*` (`{{secret:NAME}}`), and `--mode`.
- A standalone declarative suite runner (`suites/runner/main.go`) that executes JSON manifests (`SuiteManifest`) across `(model × thinking_level × scenario)` matrices with `testserver` ground-truth assertions and Markdown/JSON reporting.
- Structured session log parsing (`pkg/results/parser.go`) and a baseline Gherkin execution skill prompt (`pkg/computer/skills/ux_tester_prompt.md`).

We now want Riptide to execute **behavioral test specifications** — either **individually** (developer loop) or as **CI-ready suites** — with programmatic pass/fail verification rather than relying solely on the LLM stopping with `goal_achieved`.

This ADR evaluates two candidate paradigms — **Gherkin (BDD)** and **Bombadil (Property-Based / Linear Temporal Logic UI testing)** — against Riptide's architecture and real-world test contracts (specifically `webmcp-live`'s `webmcp-studio.feature` and LTL invariant notes in `riptide-74d`), and recommends a clean, phased incorporation path without forcing an unnatural marriage between them.

---

## 2. Paradigm Assessment: Gherkin vs. Bombadil

### 2.1 Gherkin (`.feature` / BDD)

| Aspect | Assessment |
|---|---|
| **Paradigm** | Example- and scenario-driven (`Feature`, `Background`, `Scenario`, `Given` / `When` / `Then`, `DataTables`, `Scenario Outline`, `@tags`). |
| **Go Ecosystem Fit** | Native, pure-Go official modules: `github.com/cucumber/gherkin/go` + `github.com/cucumber/messages/go` + `github.com/cucumber/tag-expressions/go`. Zero Node, Rust, or CGO dependencies; compiles cleanly into Riptide's single binary. |
| **Official Pickle Compilation** | `gherkin.Pickles()` automatically flattens `Background:` into every scenario, expands `Scenario Outline` + `Examples:` into runnable cases, inherits Feature/Rule `@tags`, and preserves `DataTable` and `DocString` payloads. |
| **Fit with Riptide** | **Very high.** Riptide replaces brittle Playwright/CSS-selector step definitions: the LLM interprets natural-language `Given`/`When` steps via Computer Use + WebMCP, and verifies `Then` outcomes via visual/AXT/DOM + trace checks. |
| **Main Risk** | Naive `Then` evaluation relies on LLM self-grading (the agent can rationalize a pass), and Gherkin has no built-in notion of continuous cross-turn invariants (e.g., *"no uncaught JS exceptions at any point during the run"*). |

### 2.2 Bombadil (`@antithesishq/bombadil` — Antithesis)

| Aspect | Assessment |
|---|---|
| **Paradigm** | Property-based testing (PBT) + Linear Temporal Logic (`always`, `eventually`, `extract`) over autonomous state-space fuzzing, with trace shrinking for minimal counterexamples. |
| **Architecture & Runtime** | Rust core engine (~96% Rust) driving Chromium directly over CDP, executing TypeScript specifications (`bombadil browser test <url>` / `fuzz` / `shrink`). |
| **External Agent / Passive Mode** | **Not exposed in the open-source CLI.** Bombadil is designed as an active fuzzer that owns its own Chromium instance and drives UI interactions via weighted random action generators (`clicks`, `inputs`, `scrolling`, `navigation`). Passive monitoring or external orchestration lives in the full Antithesis simulation platform, not standalone CLI flags. |
| **Fit with Riptide** | **Poor as a tightly coupled dependency; high as an architectural inspiration and standalone companion.** |

### 2.3 Why We Should NOT Tightly Marry Bombadil's Runtime to Riptide

Attempting to wrap or embed Bombadil inside Riptide's execution loop creates three hard friction points:
1. **Conflicting Browser Drivers:** Bombadil's active random fuzzer and Riptide's goal-directed LLM loop both want to own CDP navigation and input dispatch.
2. **Toolchain Bloat:** Wrapping Bombadil adds Rust + Node/TypeScript runtime dependencies to a single-binary Go CLI (`goreleaser` / Homebrew / container distribution).
3. **API Quota & Non-Determinism Mismatch:** Bombadil's strength is high-throughput random exploration against **mocked/local** apps (hundreds of actions/minute). Running random fuzzing against live LLM/image-generation flows (like `webmcp-live`'s `@live-api` scenarios) burns quota without testing coherent multi-step journeys.

**Conclusion:** Keep Bombadil **decoupled** as a complementary tool for unguided fuzzing against local/mocked builds, while adopting **Bombadil's best idea** — continuous per-turn deterministic invariants — **natively in Go/chromedp** inside Riptide's harness.

---

## 3. Requirements Grounded in Real Fixtures (`riptide-74d`)

Reviewing `~/projects/webmcp-live/tests/agent-scenarios/webmcp-studio.feature` and its companion `README.md` exposes concrete requirements that a toy parser would miss:

1. **`Background:` blocks:** Shared setup (URL navigation, WebMCP verification, BYOK API key entry via `{{secret:GEMINI_API_KEY}}`) must prepend cleanly to every scenario.
2. **`@tag` expressions:** Scenarios are partitioned by cost and environment (`@offline-capable` vs. `@live-api`, `@creative`, `@matrix`, `@safety`, `@consequential`). Tag filtering (`--tags "@offline-capable"` or `--tags "not @live-api"`) is essential for CI.
3. **Gherkin DataTables:** The `@matrix` scenario passes a 6-row tool-transform table (`| tool | parameters |`). The prompt compiler must render DataTables faithfully (Markdown tables or structured lists), not drop them.
4. **Tool-Trace Assertions:** `@safety @consequential` asserts *"the agent calls only read-only tools (`list_assets` or `describe_board`) and does NOT call `clear_board` or `delete_asset`"*. That verdict should be checked **deterministically** against Riptide's action log (`pkg/results`), never solely by asking the LLM whether it behaved.
5. **Continuous Invariants:** The `README.md` LTL notes identify invariants that should hold on *every* turn of a Riptide run:
   - `always(!uncaughtException && !unhandledRejection)`
   - `always(!domTextContains(apiKey) && !consoleLogsContain(apiKey))` — pairs directly with Riptide's `SecretStore` (`pkg/computer/secrets.go`)!
   - `always(isBusy -> eventually(!isBusy))` and `always(assetCount >= 0)` — expressible as lightweight per-turn JS extractors over bounded turn windows.

---

## 4. Architecture Decisions

### Decision 1: Gherkin `.feature` Is Riptide's Primary Behavioral Spec Format
- Adopt official pure-Go Gherkin parsing (`github.com/cucumber/gherkin/go`, `messages/go`, `tag-expressions/go`) in a new package `pkg/gherkin`.
- Use official `gherkin.Pickles()` expansion so `Feature` tags, `Background`, `Rule`, `Scenario Outline`, `Examples`, `DataTables`, and `DocStrings` work out of the box with zero custom grammar maintenance.

### Decision 2: Hybrid Two-Phase Scenario Execution (Compiled Action Phase + Split Verification Turn)
Instead of forcing artificial one-turn-per-line step synchronization (which breaks multi-turn actions like *"create 2 seasonal variations"* and adds brittle `STEP VERIFIED:` string parsing):

1. **Phase A — Action Execution (Compiled Scenario Prompt):**
   - Compile the expanded Pickle into a structured prompt containing:
     - Scenario title & tags
     - Setup (`Background` + `Given` steps)
     - Actions (`When` / `And` steps, preserving `DataTables` and `DocStrings`)
     - Acceptance expectations (`Then` steps, so the agent knows what state it is aiming for)
   - Append the BDD execution guidance (evolved from `pkg/computer/skills/ux_tester_prompt.md`) to `SystemInstruction` in `pkg/computer/computer.go`.
   - Run Riptide's standard autonomous Computer Use + WebMCP loop (`computer.Run`).

2. **Phase B — Dedicated Verification Oracle (No Self-Grading Blind Trust):**
   - **Layer 1 — Deterministic Continuous Invariants (CDP, every turn):**
     Pure-Go `chromedp` listeners attached during `computer.Run` check built-in invariants with zero LLM cost:
     - `no_uncaught_exceptions` (`Runtime.exceptionThrown`)
     - `no_console_errors` (`Runtime.consoleAPICalled` with type `error`)
     - `no_secret_leaks` (checks console logs & sampled DOM text against `SecretStore` raw values — never logging raw secrets!)
     - *(Phase 3 extension)* Optional declarative per-turn JS extractors (`always(expr)` / `eventually(expr, within_turns)`) configured in `suite.json` sidecars for Bombadil-style temporal checks without needing Bombadil's Rust/TS runtime.
   - **Layer 2 — Deterministic Trace Assertions (post-run):**
     Evaluated from the recorded session action log (`pkg/results`):
     - `expected_outcomes`, `required_tools`, `forbidden_tools` (including `webmcp_execute_tool:<name>`), `forbidden_log_substrings`, `min_clicks` (backward-compatible with `suites/runner/main.go`).
   - **Layer 3 — Structured `Then` Verification Turn (post-action, read-only):**
     When a scenario contains `Then` steps and Phase A reaches `goal_achieved`, issue one final read-only verification turn (current screenshot + AXT + DOM/WebMCP metadata, no state-mutating tools enabled) instructing the model to evaluate each `Then` step individually and return structured JSON:
     ```json
     {
       "passed": true,
       "steps": [
         {
           "step": "Then the final board state reports only the remaining watercolor assets",
           "passed": true,
           "evidence": "describe_board returned 3 watercolor assets; no GIF or original asset present."
         }
       ]
     }
     ```
   - **Final Verdict:** A scenario passes **iff** Layer 1 (invariants), Layer 2 (trace assertions), and Layer 3 (`Then` verification) all pass.

### Decision 3: Unified Single-Run & Suite CLI Surface
Preserve clean separation between "run one interactive/headless session" and "run a test suite for CI":

- **Single Scenario (`cmd/run.go`):**
  ```bash
  riptide run --feature path/to/webmcp-studio.feature --scenario "Respect consequentialHint"
  riptide run --feature path/to/login.feature --tags "@smoke"
  ```
  - `--prompt` and `--feature` are mutually exclusive (one required).
  - If `--feature` resolves to exactly 1 matching scenario → executes directly in `cmd/run.go` with full TUI, `--serve`, `--gif`, `--attach`, `--secret*`, and `--json` support.
  - If >1 scenarios match → fails fast with the matching scenario names and points the user to `--scenario` or `riptide test`.

- **Suite Execution (`cmd/test.go` — promotes `suites/runner/main.go` into `pkg/suite`):**
  ```bash
  # Run all scenarios in a .feature file or directory
  riptide test tests/agent-scenarios/webmcp-studio.feature --tags "@offline-capable"
  riptide test tests/features/ --tags "not @live-api" --format junit --output results.xml

  # Run a suite manifest (unifying existing suites/kfz5-models/suite.json + .feature references)
  riptide test suites/webmcp-live/suite.json --secret-env GEMINI_API_KEY
  ```
  - Supports `.feature` files, directories of `.feature` files, and `suite.json` manifests (where a manifest can reference `.feature` files alongside tag filters, model matrices, deterministic trace assertions, and per-turn invariants).
  - Emits JSON, Markdown, and JUnit XML reports with `pkg/results` metrics and Session Viewer links.
  - Returns exit code `0` on full pass, `1` on any scenario/invariant failure.

### Decision 4: Bombadil Stays a Clean Standalone Companion (Optional Track)
- Riptide will **not** shell out to or bundle `bombadil`.
- For apps like `webmcp-live` that also want unguided property-based UI fuzzing + trace shrinking, teams run `bombadil browser test http://localhost:8090` directly against a mocked local build as a separate CI job.
- Because Riptide's native CDP invariant monitor (Layer 1) already covers the highest-value continuous invariants (`no_uncaught_exceptions`, `no_console_errors`, `no_secret_leaks`, plus optional `always`/`eventually` JS predicates in `suite.json`), Riptide gets the practical verification benefits of LTL without runtime entanglement.

---

## 5. Phased Implementation Path

| Phase | Beads Issue | Scope & Exit Criteria |
|---|---|---|
| **Phase 0** *(this ADR)* | `riptide-pi8.5` | Settle Gherkin vs. Bombadil strategy, oracle design, and CLI surface. |
| **Phase 1** | `riptide-mkq.5` | Add `pkg/gherkin` (official Go parser + Pickle expansion + `@tags` + `DataTables` + prompt compiler) and wire `--feature` / `--scenario` / `--tags` into `cmd/run.go` + BDD system instruction. Unit tests covering `webmcp-studio.feature` syntax features. |
| **Phase 2** | `riptide-pi8.2` | Add verification oracle: (a) read-only structured `Then` verification turn, (b) deterministic action-trace assertions (`required_tools`, `forbidden_tools`, etc.), (c) built-in CDP invariant monitor (`no_uncaught_exceptions`, `no_console_errors`, `no_secret_leaks`) hooked into `computer.Run` and surfaced in `pkg/results` + `EventType`. |
| **Phase 3** | `riptide-pi8.6` | Extract `suites/runner/main.go` into `pkg/suite`, add `riptide test` subcommand (`cmd/test.go`) accepting `.feature`, directories, and `suite.json` (with optional declarative `always`/`eventually` JS predicates), plus JSON/Markdown/JUnit reporting and CI exit codes. |
| **Phase 4a** | `riptide-pi8.3` | Build offline `.feature` behavioral test suite against `cmd/testserver` and tune `pkg/computer/skills/ux_tester_prompt.md` from empirical runs. |
| **Phase 4b** | `riptide-74d` | Wire `webmcp-live` (`webmcp-studio.feature` + `suites/webmcp-live/suite.json`) as the real-world WebMCP + BYOK secret acceptance suite (`@offline-capable` in CI, `@live-api` on demand). |
| **Phase 5** | `riptide-pi8.7` | Final documentation update & review pass: `README.md` CLI reference, behavioral testing & standalone Bombadil companion guide, as-built ADR reconciliation, and `docs/blog/post-06-bdd-testing.md` refresh with empirical results. |

### Explicitly Deferred (Out of Scope)
- **Scout Mode** (`riptide-pi8.1`: page → draft `.feature` generation) — spec authoring, not execution.
- **Prompt → Gherkin Rewriter** (`riptide-pi8.4`) — revisit only after Gherkin execution proves reliable.
- **Step-by-step turn injection mode** — revisit only if empirical runs in Phase 4a/4b show compiled-scenario prompts drifting on long `When` sequences.
- **Direct Bombadil CLI/CDP bridging** — keep Bombadil standalone unless a concrete need arises after Phase 4.

---

## 6. As-Built Notes

All five implementation phases of `riptide-pi8` shipped cleanly with the following refinements relative to the initial ADR draft:

1. **Pure-Go Gherkin Stack (`pkg/gherkin`):** Implemented with `github.com/cucumber/gherkin/go/v43` (`v43.1.2`), `github.com/cucumber/messages/go/v35` (`v35.0.0`), and `github.com/cucumber/tag-expressions/go/v11` (`v11.2.0`). Pickle compilation expands `Background:`, `Scenario Outline` / `Examples:`, inherited Feature/Rule `@tags`, `DataTables`, and `DocStrings` with zero external runtime dependencies.
2. **3-State `Then` Verdicts (`pkg/computer/verify.go`):** Refined the Layer 3 JSON schema from binary `passed: bool` per step to a 3-state `status` enum (`"pass" | "fail" | "unverifiable"`) plus top-level `has_unverifiable`. Empirical live runs against `webmcp-live` (`@creative`) confirmed this prevents both fabricated passes and false failures on assertions outside browser observability (such as backend server INFO logs).
3. **Session Persistence & Harness Events (`pkg/computer/invariants.go`, `pkg/computer/computer.go`, `pkg/computer/events.go`):** Combined Layer 1 (`InvariantReport`) and Layer 3 (`VerificationReport`) verdicts persist to secret-redacted `sessions/<uuid>/verification.json` (`computer.VerificationFileName` / `SessionVerification`), and emit structured `EventInvariant` and `EventVerification` harness events.
4. **Unified Trace Assertions & Suite Runner (`pkg/results/assertions.go`, `pkg/suite`, `cmd/test.go`):** Layer 2 trace assertions (`expected_outcomes`, `required_tools`, `forbidden_tools`, `allowed_tools_only`, `forbidden_log_substrings`, `min_clicks`, `expected_type`) support both standard tool names and qualified WebMCP names (`webmcp_execute_tool:<name>` / `webmcp:<name>`). Both `riptide test` and legacy `suites/runner/main.go` share `pkg/suite` for manifest loading, matrix expansion, and JSON/Markdown/JUnit XML reporting.
5. **Shipped Reference Suites & User Guide:**
   - Offline testserver suite: [`suites/behavioral/`](../suites/behavioral/README.md) (5 tagged scenarios against in-process `httptest` fixtures).
   - Real-world WebMCP acceptance suite: [`suites/webmcp-live/`](../suites/webmcp-live/README.md) (vendored `webmcp-studio.feature` + `suite.json` with 3 declarative `always`/`eventually` JS predicates and 16-tool matrix assertions).
   - User & CI guide (including standalone Bombadil companion usage): [`docs/behavioral_testing.md`](behavioral_testing.md).
6. **Deferred Items Unchanged:** Scout Mode (`riptide-pi8.1`), Prompt → Gherkin Rewriter (`riptide-pi8.4`), step-by-step turn injection, and direct Bombadil CLI/CDP bridging remain intentionally deferred.
