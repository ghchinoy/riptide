# Post 6: Riptide as a Testing Agent — Gherkin + Computer Use

**Status:** Draft outline refreshed with `riptide-pi8` empirical results (Scout mode & Prompt→Gherkin rewriter remain future/deferred)  
**Source material:** [`pkg/computer/skills/ux_tester_prompt.md`](../../pkg/computer/skills/ux_tester_prompt.md), [`docs/behavioral_testing_adr.md`](../behavioral_testing_adr.md), [`docs/behavioral_testing.md`](../behavioral_testing.md), [`suites/behavioral/`](../../suites/behavioral/README.md), [`suites/webmcp-live/`](../../suites/webmcp-live/README.md)  
**Target audience:** QA engineers, frontend developers, teams using BDD workflows  
**Estimated length:** 2,000–2,600 words  
**Shipped dependencies:** `riptide-pi8.5` (ADR), `riptide-mkq.5` (`pkg/gherkin` + `run --feature`), `riptide-pi8.2` (3-layer verification oracle), `riptide-pi8.6` (`riptide test` + CI reporters), `riptide-pi8.3` (offline testserver suite), `riptide-74d` (`webmcp-live` acceptance suite)  
**Deferred / future work:** `riptide-pi8.1` (Scout mode: page → draft `.feature`), `riptide-pi8.4` (Prompt → Gherkin rewriter)  
**bd epic:** `riptide-pi8`

---

## Angle

Most computer use agent demos show an agent doing something useful *for a user* on the web. This post shows an agent doing something useful *for developers and QA teams*: executing natural-language Gherkin `.feature` specifications directly against live or local apps — without brittle CSS selectors — and grading every run with a **3-layer verification oracle** that refuses to take the LLM's own word for `goal_achieved`.

Along the way, we hit two design insights that shaped the architecture:
1. **Why 3-state `Then` verdicts (`pass | fail | unverifiable`) matter** — naive boolean LLM self-grading either hallucinates a pass on unobservable backend assertions or triggers false CI failures.
2. **The Bombadil LTL discovery** — evaluating Antithesis's `@antithesishq/bombadil` showed why unguided random fuzzing and goal-directed LLM execution should stay decoupled, while adapting Bombadil's best idea (continuous per-turn LTL invariants) natively in Go/`chromedp`.

---

## Outline

### Hook / Intro (150 words)
- Writing and maintaining selector-driven UI tests is slow and brittle. Yet teams already express acceptance criteria in plain English Gherkin (`Given` / `When` / `Then`).
- Instead of gluing `.feature` files to Playwright step definitions and CSS selectors, Riptide compiles official Gherkin Pickles directly into structured prompts for Gemini Computer Use + WebMCP, and runs them with `riptide run --feature` (developer loop) or `riptide test` (CI suites with JSON, Markdown, and JUnit XML output).
- The core engineering challenge isn't getting an agent to click through a scenario — it's **verifying** whether the scenario actually passed without blindly trusting the agent's self-grade.

### 1. From Pure-Go Gherkin Parsing to the UX Tester Skill (250 words)
- Official pure-Go Cucumber stack (`gherkin/v43`, `messages/v35`, `tag-expressions/v11`) in `pkg/gherkin`: zero Node, Rust, or CGO dependencies, preserving Riptide's single-binary distribution.
- Official Pickle compilation flattens `Background:` blocks, expands `Scenario Outline` + `Examples:`, inherits Feature/Rule `@tags`, and preserves `DataTables` and `DocStrings`.
- `pkg/computer/skills/ux_tester_prompt.md`: the Behavioral QA Tester skill automatically injected when `--mode bdd` (the default for `--feature`) runs — translating `Setup (Given)`, `Actions (When/And)`, and `Expected Outcomes (Then)` while forbidding unobserved hallucinations and safety overrides.
- BYOK secret handling (`{{secret:NAME}}` via `--secret`, `--secret-file`, `--secret-env`): raw credentials are injected strictly at CDP input time and redacted from prompts, `session.log`, and `verification.json`.

### 2. The 3-Layer Verification Oracle & The Bombadil LTL Discovery (450 words)
- **Why `goal_achieved` is not a test verdict:** an agent can declare victory after a silent JS error, a skipped tool call, or a rationalized `Then` check.
- **The Bombadil LTL Discovery:**
  - We evaluated Antithesis's `@antithesishq/bombadil` (Rust + TypeScript property-based UI fuzzer with Linear Temporal Logic and trace shrinking).
  - *Why not marry the runtimes:* Bombadil's active random fuzzer and Riptide's goal-directed LLM loop both want to own CDP; bundling Bombadil pulls Rust + Node toolchains into a Go CLI; and random fuzzing burns live LLM/image-gen API quota instead of testing coherent user journeys.
  - *The synthesis:* Keep Bombadil decoupled as a standalone companion job against **mocked local builds** (`bombadil browser test http://localhost:8090`), while adopting its continuous LTL invariant model **natively in Go/`chromedp`** as Layer 1 of Riptide's oracle.
- **The 3 Layers (PASS iff Layer 1 ∧ Layer 2 ∧ Layer 3):**
  - **Layer 1 — Continuous Native CDP Invariants (`pkg/computer/invariants.go`):** runs every turn with zero LLM cost — `no_uncaught_exceptions`, `no_console_errors`, `no_secret_leaks` (scanning console, exceptions, and sampled DOM text against `SecretStore`), plus optional declarative `always` and `eventually` (`within_turns`) JS predicates in `suite.json`.
  - **Layer 2 — Deterministic Action-Trace & Testserver Assertions (`pkg/results/assertions.go`):** checks `expected_outcomes`, `required_tools`, `forbidden_tools`, `allowed_tools_only` (including qualified WebMCP names like `webmcp_execute_tool:clear_board`), `forbidden_log_substrings`, `min_clicks`, and `expected_type`.
  - **Layer 3 — Read-Only Structured `Then` Turn (`pkg/computer/verify.go`):** after `goal_achieved`, one final zero-tool `GenerateContent` turn (`temperature=0`, `ResponseMIMEType="application/json"`) evaluates every `Then` step against the final screenshot, AXTree, URL, and action summary, outputting `pass`, `fail`, or `unverifiable` — persisted to secret-redacted `sessions/<uuid>/verification.json`.

### 3. Empirical Results: Offline Testserver & Live WebMCP Studio (650 words)
*Ground every claim in verified runs rather than synthetic demos.*

#### A. Offline `testserver` `@smoke` E2E 3-Layer Oracle (`suites/behavioral/suite.json`)
- **Run:** `gemini-helium` (`LOW` thinking), `Basic Form Click & Type` against in-process `httptest` testserver (`session 54a7b811-ccdd-49db-b807-a99ea88dd2dc`).
- **Metrics:** **PASS** (`goal_achieved`), **5 turns**, **24.00s** wall time, 48,468 total tokens.
- **All 3 oracle layers verified end-to-end:**
  - *Layer 1 (`verification.json`):* `passed=true`, **10 invariant checks run**, **0 violations**.
  - *Layer 2 (ground-truth testserver):* `testserver_clicks={basic: 1}`, `testserver_type="Agent Smith"` — **PASS**.
  - *Layer 3 (read-only `Then` turn):* `passed=true`, `has_unverifiable=false`, **2/2 `Then` steps PASS** citing concrete screenshot + AXTree evidence.
  - *CI reporting:* emitted JSON, Markdown, and valid JUnit XML (`junit.xml`).

#### B. Live `webmcp-live` `@creative` Run (`suites/webmcp-live/webmcp-studio.feature`)
- **Run:** Hybrid DOM + WebMCP creative workflow against `https://webmcp-live.ghc.wtf/` on `gemini-helium`.
- **Metrics:** **15 turns**, **14 actions**, **2m 03s** wall time, **0 errors, 0 hallucinations, 0 loops**.
- **Two standout findings:**
  1. **Zero-leak BYOK mapping:** `{{secret:GEMINI_API_KEY}}` was automatically mapped into the BYOK API key panel via `SecretStore` without raw key exposure in prompts, logs, or DOM invariant checks.
  2. **Honest `UNVERIFIABLE` verdict in action:** The feature's third `Then` step asserted *"no API keys, prompts, or tool arguments leak into server INFO logs."* Because server-side INFO logs are invisible from the browser surface, Layer 3 refused to hallucinate a pass (or falsely fail the run) and returned **`UNVERIFIABLE`** with an explicit explanation — proving why 3-state `pass | fail | unverifiable` verdicts are essential for trustworthy BDD automation.

#### C. Live `webmcp-live` `@matrix` Run (`suites/webmcp-live/webmcp-studio.feature`)
- **Run:** Full 16-of-17 WebMCP tool matrix (Canvas + `ffmpeg.wasm` local transforms, 6-row Gherkin `DataTable`, non-square GIF animation, WebP conversion, and cleanup) on `gemini-helium`.
- **Metrics:** **21 turns**, **20 actions** (exact 1 action/turn cadence), **2m 02s** wall time, **16/16 WebMCP tools PASS**.
- **Graceful schema adaptation:** The vendored Gherkin DataTable listed `rotate_flip_image` with `operation="flip_horizontal"`, whereas the live page's WebMCP tool schema expects `flip="horizontal"`. Instead of failing on a brittle step-definition mismatch or hallucinating a nonexistent tool, the agent inspected the discovered WebMCP schema and adapted cleanly to `flip="horizontal"` on the fly.

### 4. Case Study: Hybrid Human-Agent Gherkin Scenario ("Escape the Mines") (250 words)
- **Scenario Specification:** [`docs/test_scenarios/maze_game.feature`](../test_scenarios/maze_game.feature)
- **Validation Log:** [`docs/validation/maze_game_results.md`](../validation/maze_game_results.md)
- Demonstrates `--attach` debugging workflows: a developer launches Chrome with `--remote-debugging-port=9222`, opens a tab, and attaches Riptide via `--attach http://127.0.0.1:9222 --tab-id <ID>`.
- Probe-driven rules discovery (clicking "Run" vs. `Enter`, decorative directional arrows vs. native CDP `Arrow*` key events) and target-preservation (detaching cleanly without closing the developer's tab).

### 5. Running Behavioral Suites in CI & The Benchmark Loop (250 words)
- `riptide test <target>` unifies single `.feature` files, feature directories, and `suite.json` manifests (with `--tags`, `--scenarios`, `--models`, `--thinking-levels`, `--dry-run`, `--format json,markdown,junit`, and exit code `0`/`1`).
- Fail-closed headless safety: `riptide test` passes a `nil` `SafetyHandler`, so consequential WebMCP tools (`clear_board`, `delete_asset`) are refused unless `--allow-consequential-webmcp` or scenario-level `"allow_consequential_webmcp": true` is explicitly granted — verified deterministically by the `@safety @offline-capable` scenario.
- Connection to Post 5 (benchmarking): offline `suites/behavioral/` `.feature` scenarios double as reproducible regression benchmarks across models and thinking levels.

### 6. What's Next (Intentionally Deferred Work) (200 words)
*Keep future ideas clearly separated from what shipped in `riptide-pi8`.*
- **Scout Mode (`riptide-pi8.1` — future/deferred):** Point Riptide at a URL to visually inventory the page (`get_page_layout`, `get_accessibility_tree`) and generate a draft `.feature` file for engineers to review and tighten. Deliberately deferred until behavioral *execution* and *verification* proved solid.
- **Prompt → Gherkin Rewriter (`riptide-pi8.4` — future/deferred):** Rewriting ad-hoc natural-language prompts into formal `Given`/`When`/`Then` scenarios prior to execution — deferred until empirical suite runs establish where structured compilation helps most.
- **Step-by-step turn injection (future/deferred):** Compiled full-scenario prompts achieved 1 action/turn over 21 turns on `@matrix`; per-step turn gating will only be revisited if longer multi-page workflows show drift.

### Conclusion (150 words)
- Behavioral testing with Riptide isn't "replace Playwright with an LLM and hope for the best." It's pairing natural-language Gherkin specifications with deterministic guardrails: continuous CDP invariants (inspired by Bombadil), action-trace assertions, and an independent read-only 3-state `Then` oracle.
- That combination turns computer use from an impressive demo into something a CI pipeline can actually trust.

---

## Verified Artifacts & Evidence Map

- **User & CI Guide:** [`docs/behavioral_testing.md`](../behavioral_testing.md)
- **As-Built ADR:** [`docs/behavioral_testing_adr.md`](../behavioral_testing_adr.md)
- **Offline Behavioral Suite:** [`suites/behavioral/testserver.feature`](../../suites/behavioral/testserver.feature) + [`suites/behavioral/suite.json`](../../suites/behavioral/suite.json)
- **Live WebMCP Acceptance Suite:** [`suites/webmcp-live/webmcp-studio.feature`](../../suites/webmcp-live/webmcp-studio.feature) + [`suites/webmcp-live/suite.json`](../../suites/webmcp-live/suite.json)
- **UX Tester Skill Prompt:** [`pkg/computer/skills/ux_tester_prompt.md`](../../pkg/computer/skills/ux_tester_prompt.md)
