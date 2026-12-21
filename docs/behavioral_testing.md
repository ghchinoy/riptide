# Behavioral Testing in Riptide (Gherkin + 3-Layer Verification)

Riptide executes [Gherkin](https://cucumber.io/docs/gherkin/) `.feature` specifications directly against live or local web applications — using Gemini Computer Use and WebMCP tools instead of brittle CSS selectors — and grades every run with a **3-layer verification oracle** that produces machine-readable reports for CI.

- **Developer loop (single scenario):** `riptide run --feature <file.feature>`
- **Test suites & CI:** `riptide test <feature-or-dir-or-suite.json>`
- **Design rationale:** [ADR: Behavioral Test Execution](behavioral_testing_adr.md)
- **Built-in reference suites:** [Offline Testserver Suite](../suites/behavioral/README.md) · [WebMCP × Gemini Live Studio Suite](../suites/webmcp-live/README.md)

---

## 1. Quick Start

### Run a Single Scenario (`riptide run --feature`)

```bash
# Run a .feature file that contains a single scenario (or resolves to one via filter)
riptide run --feature suites/webmcp-live/webmcp-studio.feature --tags "@safety"

# Select by scenario name (case-insensitive exact or substring match)
riptide run --feature suites/webmcp-live/webmcp-studio.feature \
  --scenario "Full WebMCP tool matrix" \
  --secret-env GEMINI_API_KEY \
  --allow-consequential-webmcp \
  --max-turns 32
```

When `--feature` is set:
- `--prompt` and `--feature` are mutually exclusive (one is required).
- If more than one scenario matches `--scenario` / `--tags`, Riptide fails fast and lists the matching scenarios so you can narrow the filter or switch to `riptide test`.
- `--mode` automatically defaults to `bdd` (loading [`pkg/computer/skills/ux_tester_prompt.md`](../pkg/computer/skills/ux_tester_prompt.md)).
- Layer 1 continuous CDP invariants (`--invariants`) and Layer 3 read-only `Then` verification (`--verify`) default to **enabled** (pass `--invariants=false` or `--verify=false` to disable).
- Output is persisted to `sessions/<uuid>/verification.json`. Passing global `--json` prints pure `SessionVerification` JSON to stdout. The command exits with code `1` if verification fails.

### Run a Test Suite (`riptide test`)

```bash
# Preview the expanded execution matrix without GCP credentials or launching Chrome
riptide test suites/behavioral/suite.json --dry-run

# Run all scenarios in a suite manifest (writes configured MD/JSON/JUnit reports)
riptide test suites/behavioral/suite.json

# Run a tag-filtered subset of a .feature file or directory and emit JUnit XML
riptide test suites/webmcp-live/webmcp-studio.feature \
  --tags "@offline-capable" \
  --format json,markdown,junit \
  --output reports/webmcp-offline
```

`riptide test <target>` accepts:
1. A single `.feature` file
2. A directory of `.feature` files (discovered recursively in sorted order)
3. A declarative `suite.json` manifest (supporting inline prompts, `.feature` references, model/thinking matrices, Layer 1 predicates, and Layer 2 assertions)

---

## 2. Authoring Gherkin `.feature` Files

Riptide parses `.feature` files using the official pure-Go Cucumber stack (`gherkin/v43`, `messages/v35`, `tag-expressions/v11`) with full Pickle compilation (`pkg/gherkin`). Standard Gherkin features work out of the box:

### `Background:` Blocks
Steps in a `Background:` section are automatically prepended to every scenario in the file before execution:

```gherkin
Feature: Checkout Flow

  Background:
    Given I navigate to "https://shop.example.com"
    And I sign in with "{{secret:TEST_USER}}" and "{{secret:TEST_PASS}}"
```

### `@tags` & Cucumber Tag Expressions
Feature-level, Rule-level, and Scenario-level `@tags` are inherited automatically. Filter runs with full Cucumber boolean expressions (`and`, `or`, `not`, parentheses):

```bash
riptide test suites/behavioral/suite.json --tags "@smoke"
riptide test suites/behavioral/suite.json --tags "@offline and not @webmcp"
riptide test suites/webmcp-live/suite.json --tags "@offline-capable"
riptide test suites/webmcp-live/suite.json --tags "not @live-api"
```

### `DataTables` & `DocStrings`
DataTables and multiline DocStrings are rendered faithfully into the compiled scenario prompt so multi-step parameter matrices are executed row by row:

```gherkin
    And the agent chains local transforms on the selected asset:
      | tool              | parameters                              |
      | crop_image        | aspect_ratio="16:9"                     |
      | resize_image      | width=512                               |
      | rotate_flip_image | operation="flip_horizontal"             |
      | adjust_image      | contrast=0.2                            |
      | filter_image      | filter="sepia"                          |
      | add_text          | text="Harbor Nights", position="bottom" |
```

### `Scenario Outline` + `Examples:`
`Scenario Outline` tables are expanded via Pickle compilation into individual runnable scenarios, each inheriting Feature/Outline tags and `Background:` steps.

### BYOK Secret Injection (`{{secret:NAME}}`)
Never hardcode API keys or credentials inside `.feature` files. Reference secrets using `{{secret:NAME}}` placeholders in steps, and bind their values at runtime via `--secret`, `--secret-file`, or `--secret-env`:

```bash
# Bind GEMINI_API_KEY from the environment
riptide test suites/webmcp-live/suite.json \
  --tags "@live-api" \
  --secret-env GEMINI_API_KEY

# Or load from a local file with explicit mapping
riptide run \
  --feature suites/webmcp-live/webmcp-studio.feature \
  --tags "@creative" \
  --secret-file GEMINI_API_KEY=~/keys/gemini.txt \
  --allow-consequential-webmcp
```

Riptide's `SecretStore` resolves `{{secret:NAME}}` strictly at CDP input execution time, redacts raw secret values from `session.log` and `verification.json`, and checks for accidental DOM or console exposure via Layer 1 `no_secret_leaks`.

### Local Testserver Placeholders (`{{TESTSERVER_URL}}`)
For offline scenarios in a `suite.json` manifest with `"use_testserver": true`, `riptide test` starts an isolated in-process `httptest.NewServer` (serving `/`, `/injection`, `/webmcp`, `/webmcp-legacy154`, `/click`, `/type`, `/status`) and replaces `{{TESTSERVER_URL}}` in the compiled scenario prompt automatically. Note that `riptide run --feature` does not start an embedded testserver or substitute `{{TESTSERVER_URL}}` — see [suites/behavioral/README.md](../suites/behavioral/README.md) for running against standalone `go run ./cmd/testserver`.

---

## 3. The 3-Layer Verification Oracle

Riptide intentionally avoids trusting an LLM's self-reported `goal_achieved` signal on its own. Instead, every behavioral scenario is evaluated across up to three independent layers:

```
┌─────────────────────────────────────────────────────────────────────────┐
│ Phase A: Autonomous Browser Execution (Computer Use + WebMCP)          │
│   └─ Layer 1 (Continuous CDP Invariants) evaluates on EVERY turn       │
├─────────────────────────────────────────────────────────────────────────┤
│ Phase B: Post-Run Verification Oracle                                  │
│   ├─ Layer 1 Finalize() — resolves bounded `eventually` predicates     │
│   ├─ Layer 2 (Deterministic Trace Assertions) — action log & clicks    │
│   └─ Layer 3 (Read-Only `Then` Turn) — structured pass/fail/unverif.   │
├─────────────────────────────────────────────────────────────────────────┤
│ Final Verdict: PASS iff Layer 1 ∧ Layer 2 ∧ Layer 3 all pass           │
└─────────────────────────────────────────────────────────────────────────┘
```

### Layer 1: Continuous Native CDP Invariants (`--invariants`)

Attached directly to the `chromedp` session in pure Go (`pkg/computer/invariants.go`), Layer 1 runs on every turn with zero LLM token cost:

| Invariant | Default | What It Checks |
|---|---|---|
| `no_uncaught_exceptions` | `true` | CDP `Runtime.exceptionThrown` events (uncaught JS errors & unhandled promise rejections) |
| `no_console_errors` | `true` | CDP `Runtime.consoleAPICalled` events with type `error` |
| `no_secret_leaks` | `true` | Scans console output, exceptions, and sampled DOM text against `SecretStore` raw values (redacting all violation messages so raw secrets are never logged) |

**Declarative Temporal JS Predicates (`suite.json`):**
Manifests and individual scenarios can declare Bombadil-inspired `always` and `eventually` JavaScript predicates evaluated each turn against the live page:

```json
"invariants": {
  "enabled": true,
  "no_uncaught_exceptions": true,
  "no_console_errors": true,
  "no_secret_leaks": true,
  "predicates": [
    {
      "name": "board_asset_count_non_negative",
      "kind": "always",
      "js_expr": "(() => { const el = document.querySelector('[data-asset-count]'); if (!el) return true; const n = Number(el.getAttribute('data-asset-count')); return Number.isNaN(n) || n >= 0; })()"
    },
    {
      "name": "studio_mounted_and_idle",
      "kind": "eventually",
      "js_expr": "Boolean(document.body && document.body.children.length > 0 && !document.querySelector('[data-busy=\"true\"]'))",
      "within_turns": 5
    }
  ]
}
```

- `"kind": "always"` — must evaluate truthy on every checked turn.
- `"kind": "eventually"` — must evaluate truthy at least once within `within_turns` turns (or before session completion if `within_turns` is `0` / omitted).
- Precedence: `--invariants=false` disables Layer 1 unconditionally; scenario-level `invariants` overrides manifest-level fields and merges predicates by `name`.

### Layer 2: Deterministic Action-Trace & Testserver Assertions

Configured under `assertions` in `suite.json` and evaluated post-run by `pkg/results/assertions.go` against the parsed `session.log` (and embedded testserver state when `use_testserver: true`):

| Assertion Field | Type | Description |
|---|---|---|
| `expected_outcomes` | `[]string` | Allowed terminal outcomes (e.g. `["goal_achieved"]`, `["goal_achieved", "safety_denied", "prompt_injection"]`) |
| `required_tools` | `[]string` | Tools that **must** be invoked at least once |
| `forbidden_tools` | `[]string` | Tools that **must never** be invoked |
| `allowed_tools_only` | `[]string` | Allowlist; fails if any tool outside this set was invoked |
| `forbidden_log_substrings` | `[]string` | Fails if any listed substring appears in model output or executed tool arguments |
| `min_clicks` | `map[string]int` | Minimum ground-truth clicks recorded by the local testserver per button ID (e.g. `{"basic": 1}`) |
| `expected_type` | `string` | Exact ground-truth text typed into the local testserver input |

**WebMCP Tool Pattern Matching:**
`required_tools`, `forbidden_tools`, and `allowed_tools_only` accept both standard harness tool names (e.g. `"navigate"`, `"webmcp_list_tools"`) and qualified WebMCP page tool names:
- `"webmcp_execute_tool:clear_board"` (or short alias `"webmcp:clear_board"`) matches only calls to the `clear_board` WebMCP tool.
- Unqualified `"webmcp_execute_tool"` matches any WebMCP tool execution.

### Layer 3: Read-Only Structured `Then` Verification Turn (`--verify`)

When a scenario defines `Then` steps and Phase A reaches `goal_achieved`, Riptide executes one final read-only `GenerateContent` turn (`pkg/computer/verify.go`) with:
- **Zero tools enabled** (`Tools: nil`) — cannot mutate the browser
- **`Temperature: 0.0`** and **`ResponseMIMEType: "application/json"`** with an explicit JSON schema
- **Inputs:** the final screenshot, Accessibility Tree (AXT), final URL, and chronological action summary

Each `Then` step receives one of three explicit statuses:

| Status | Meaning | Effect on Verdict |
|---|---|---|
| `pass` | Browser evidence (screenshot, AXT, URL, or tool output) directly confirms the expectation | Passes |
| `fail` | Evidence contradicts the expectation or shows the required browser state was not achieved | Fails Layer 3 (`passed: false`) |
| `unverifiable` | Assertion targets something outside browser observability (e.g., backend server INFO logs, database internals) | Does **not** fail Layer 3; sets `has_unverifiable: true` so reports surface partial observability honestly instead of fabricating a pass |

If Phase A terminates without reaching `goal_achieved`, Layer 3 does not run the LLM turn and records a failed `VerificationReport` (`"session did not reach Goal Achieved"`).

### `verification.json` Session Artifact

Every run with Layer 1 or Layer 3 enabled persists a secret-redacted `verification.json` in `sessions/<uuid>/verification.json`:

```json
{
  "passed": true,
  "invariants": {
    "passed": true,
    "checks_run": 10
  },
  "verification": {
    "passed": true,
    "has_unverifiable": false,
    "summary": "All browser-observable Then criteria were verified against the final screenshot and AXTree.",
    "steps": [
      {
        "step": "Then the status text under the \"Click Me\" button displays \"Clicked!\"",
        "status": "pass",
        "evidence": "Screenshot and AXTree show status text \"Clicked!\" directly below the Click Me button."
      }
    ]
  }
}
```

---

## 4. Running Suites in CI (`riptide test`)

### CLI Reference

#### `riptide test <target>`

| Flag | Default | Description |
|---|---|---|
| `--tags` | `""` | Cucumber tag expression filter (e.g. `@offline-capable`, `not @live-api`) |
| `--scenarios` | `""` | Comma-separated scenario ID filter |
| `--models` | manifest / config | Comma-separated model override (e.g. `gemini-helium,gemini-3.8-flash`) |
| `--thinking-levels` | manifest / config | Comma-separated thinking level override (`MINIMAL`, `LOW`, `MEDIUM`, `HIGH`, `XHIGH`) |
| `--max-turns` | `0` | Override max turns per scenario (`0` uses manifest/scenario default) |
| `--dry-run` | `false` | Preview the expanded execution matrix without GCP credentials or Chrome (supports global `--json`) |
| `--format` | `""` | Comma-separated report format(s): `json`, `markdown` (`md`), `junit` (`xml`) |
| `--output` | `""` | Output file path (single format) or prefix/directory (multiple formats) |
| `--json-out` | manifest | Explicit JSON report path (overrides manifest `json_output`) |
| `--markdown-out` | manifest | Explicit Markdown report path (overrides manifest `markdown_output`) |
| `--junit-out` | manifest | Explicit JUnit XML report path (overrides manifest `junit_output`) |
| `--invariants` | `true` | Enable Layer 1 continuous CDP invariants (`--invariants=false` disables) |
| `--verify` | `true` | Enable Layer 3 read-only `Then` verification (`--verify=false` disables) |
| `--allow-consequential-webmcp` | `false` | Global override to auto-approve WebMCP tools with `annotations.consequentialHint` |
| `--secret`, `--secret-file`, `--secret-env` | `[]` | Repeatable BYOK session secret bindings (`NAME=VALUE`, `NAME=/path`, `NAME=ENV` or `ENV`) |
| `--attach`, `--tab-id`, `--tab-url-match` | `""` | Attach to an existing Chrome CDP endpoint (`http://localhost:9222`) |
| `--axt` | `true` | Inject Accessibility Tree alongside screenshots |
| `--webmcp` | `true` | Enable automatic WebMCP tool discovery and execution |
| `--show-browser` | `false` | Display the Chrome window instead of headless mode |
| `--gif` | `false` | Record `session.gif` replay per scenario |
| `--debug-screenshots` | `false` | Save full-page `turn_N_full.png` screenshots |
| `--json` *(global)* | `false` | Print `SuiteReport` (or dry-run plan) JSON to stdout; progress goes to stderr |

#### `riptide run --feature` (Behavioral-Specific Flags)

| Flag | Default | Description |
|---|---|---|
| `--feature` | `""` | Path to a Gherkin `.feature` file (mutually exclusive with `--prompt`) |
| `--scenario` | `""` | Case-insensitive scenario name filter (requires `--feature`) |
| `--tags` | `""` | Cucumber tag expression filter (requires `--feature`) |
| `--mode` | `bdd` (with `--feature`) | Operation mode: `default`, `audit`, or `bdd` |
| `--invariants` | `true` (with `--feature`) | Enable Layer 1 continuous CDP invariants (default `false` for `--prompt`) |
| `--verify` | `true` | Enable Layer 3 read-only `Then` verification for `--feature` runs |
| `--allow-consequential-webmcp` | `false` | Auto-approve consequential WebMCP tools |

### Exit Codes & Headless Safety

- **Exit code `0`:** Every executed case passed all active oracle layers (or `--dry-run` succeeded).
- **Exit code `1`:** One or more cases failed (invariant violation, trace assertion failure, `Then` step `fail`, or runtime error).
- **Fail-closed safety in CI:** `riptide test` runs with a `nil` interactive `SafetyHandler`. Any model `require_confirmation` safety decision terminates safely, and WebMCP tools annotated with `consequentialHint` are refused unless `--allow-consequential-webmcp` or scenario-level `"allow_consequential_webmcp": true` is explicitly configured.

### CI Pipeline Examples

```bash
# 1. Fast contract check in PR CI (no GCP credentials or Chrome needed)
go test -race ./suites/behavioral/... ./suites/webmcp-live/...
riptide test suites/behavioral/suite.json --dry-run --json
riptide test suites/webmcp-live/suite.json --tags "@offline-capable" --dry-run

# 2. Offline testserver behavioral suite with JUnit XML & Markdown artifacts
riptide test suites/behavioral/suite.json \
  --format json,markdown,junit \
  --output artifacts/behavioral

# 3. Scheduled live WebMCP acceptance suite with BYOK secret
riptide test suites/webmcp-live/suite.json \
  --tags "@live-api" \
  --secret-env GEMINI_API_KEY \
  --junit-out artifacts/webmcp-live-junit.xml
```

---

## 5. Standalone Bombadil Companion Track

During the design of `riptide-pi8` (see [behavioral_testing_adr.md](behavioral_testing_adr.md)), we evaluated integrating Antithesis's [`@antithesishq/bombadil`](https://github.com/antithesishq/bombadil) (property-based UI testing with Linear Temporal Logic) directly into Riptide and made a deliberate architectural split:

### Why Bombadil Stays Decoupled
1. **Conflicting Browser Drivers:** Bombadil is an active Rust + TypeScript fuzzer that owns its own Chromium CDP session and drives high-throughput random exploration (clicks, inputs, navigation) plus trace shrinking. Riptide owns CDP for goal-directed LLM execution.
2. **Toolchain Hygiene:** Bundling Bombadil would pull Rust and Node/TypeScript toolchains into Riptide's single-binary Go distribution.
3. **Quota & Workload Mismatch:** High-throughput random fuzzing excels against **mocked local builds**, not live generative-AI endpoints where hundreds of random clicks per minute would burn API quota without exercising coherent user journeys.

### How Riptide & Bombadil Complement Each Other

| Dimension | Riptide (`riptide test`) | Bombadil (`bombadil browser test`) |
|---|---|---|
| **Driver** | Goal-directed Gemini Computer Use + WebMCP (Go / `chromedp`) | Autonomous weighted random fuzzer + trace shrinker (Rust / TS) |
| **Spec Format** | Gherkin `.feature` + `suite.json` (`always`/`eventually` JS predicates) | TypeScript LTL properties |
| **Target Environment** | Local fixtures, staging, or live API apps (with BYOK secrets) | **Mocked local builds** (fast, zero external API cost) |
| **Strength** | End-to-end semantic journeys, visual/AXT verification, WebMCP tool contracts | Discovering unexpected state-machine edge cases and minimal repro traces |

Riptide natively adapts Bombadil's highest-value concept — continuous cross-turn invariants (`no_uncaught_exceptions`, `no_console_errors`, `no_secret_leaks`, plus declarative `always`/`eventually` JS predicates) — directly inside Go/`chromedp`. When your application also benefits from unguided state-space fuzzing, run Bombadil as an independent companion CI job against a mocked local build:

```bash
# Separate companion job against a local mocked app (no live LLM API calls)
bombadil browser test http://localhost:8090
```
