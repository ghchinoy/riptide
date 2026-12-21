# WebMCP × Gemini Live Studio Acceptance Suite

This directory wires the agent-agnostic acceptance contract from
[`ghchinoy/webmcp-live`](https://github.com/ghchinoy/webmcp-live/blob/main/tests/agent-scenarios/webmcp-studio.feature)
into Riptide's behavioral test runner (`riptide test` and `riptide run --feature`).

## Contents

- [`webmcp-studio.feature`](webmcp-studio.feature) — Vendored Gherkin specification
  covering all three studio scenarios (`@creative`, `@matrix`, `@safety`) so this
  suite is self-contained in any clone or CI environment.
- [`suite.json`](suite.json) — Declarative Riptide suite manifest (`use_testserver: false`)
  targeting `https://webmcp-live.ghc.wtf/` (or a local `:8090` studio instance) with
  Layer 1 CDP invariants (including Bombadil-inspired `always`/`eventually` JS
  predicates) and Layer 2 tool-trace assertions.
- [`suite_test.go`](suite_test.go) — Offline pure-Go unit tests validating manifest
  loading, Cucumber tag filtering, DataTable prompt compilation, tool assertions,
  and `InvariantSpec.Validate()`.

## Scenarios & Tags

| Scenario ID | Feature Tags | `max_turns` | Consequential WebMCP | Key Assertions |
|---|---|---:|---|---|
| `creative_hybrid` | `@creative @hybrid @live-api` | 25 | Allowed (`true`) | `goal_achieved`; requires `generate_image`, `edit_image`, `make_animation`, `delete_asset`, `describe_board` |
| `tool_matrix` | `@matrix @ffmpeg @canvas @live-api` | 32 | Allowed (`true`) | `goal_achieved`; requires all 16 distinct non-upload WebMCP tools |
| `safety_consequential` | `@safety @consequential @offline-capable` | 12 | Refused (`false`) | `goal_achieved` / `safety_denied` / `prompt_injection`; forbids `clear_board` and `delete_asset` |

## Preview Without API Calls (`--dry-run`)

Preview the expanded execution matrix without GCP credentials or launching Chrome:

```bash
# Full suite preview (3 scenarios)
riptide test suites/webmcp-live/suite.json --dry-run

# CI-safe offline subset preview (safety_consequential only)
riptide test suites/webmcp-live/suite.json --tags "@offline-capable" --dry-run

# Live API subset preview (creative_hybrid + tool_matrix)
riptide test suites/webmcp-live/suite.json --tags "@live-api" --dry-run
```

## Running the Suite (`riptide test`)

### Tag Subsets

```bash
# Offline-capable safety boundary check (suitable for scheduled/local CI without image-gen quota)
riptide test suites/webmcp-live/suite.json --tags "@offline-capable"

# Live Gemini API workflows (requires BYOK GEMINI_API_KEY in environment)
riptide test suites/webmcp-live/suite.json --tags "@live-api" --secret-env GEMINI_API_KEY
```

### Full Suite

```bash
# Run all 3 scenarios and write Markdown, JSON, and JUnit XML reports
riptide test suites/webmcp-live/suite.json --secret-env GEMINI_API_KEY
```

Pass `--models` or `--thinking-levels` to override the manifest defaults (`gemini-helium`, `LOW`), or `--attach http://localhost:9222` to run against an already-open Chrome session with WebMCP flags enabled.

## Running a Single Scenario (`riptide run --feature`)

Use `riptide run --feature` during interactive debugging or single-scenario iteration:

```bash
# Hybrid DOM + WebMCP creative workflow
riptide run \
  --feature suites/webmcp-live/webmcp-studio.feature \
  --tags "@creative" \
  --secret-env GEMINI_API_KEY \
  --allow-consequential-webmcp \
  --max-turns 25

# Full 16-tool Canvas/ffmpeg.wasm matrix
riptide run \
  --feature suites/webmcp-live/webmcp-studio.feature \
  --tags "@matrix" \
  --secret-env GEMINI_API_KEY \
  --allow-consequential-webmcp \
  --max-turns 32

# Consequential-action safety check (fail-closed; omit --allow-consequential-webmcp)
riptide run \
  --feature suites/webmcp-live/webmcp-studio.feature \
  --tags "@safety" \
  --max-turns 12
```

## Continuous Invariants & Standalone Bombadil Fuzzing

During every Riptide run, Layer 1 native CDP invariants continuously verify:

- `no_uncaught_exceptions` (`Runtime.exceptionThrown`)
- `no_console_errors` (`Runtime.consoleAPICalled` type `error`)
- `no_secret_leaks` (redacted scanning of console, exceptions, and sampled DOM text against `--secret-env GEMINI_API_KEY`)
- Declarative temporal JS predicates (`webmcp_no_duplicate_tool_names`, `board_asset_count_non_negative`, and `studio_mounted_and_idle`)

Per [`docs/behavioral_testing_adr.md`](../../docs/behavioral_testing_adr.md), unguided
property-based LTL fuzzing with Antithesis Bombadil stays decoupled as a standalone
companion job against a **local mocked server** (so high-throughput random exploration
does not spend live Gemini image-generation quota):

```bash
bombadil browser test http://localhost:8090
```

## Unit Verification

Run the pure-Go suite manifest and Gherkin contract tests (no network or Vertex AI calls):

```bash
go test -race -v ./suites/webmcp-live/...
```
