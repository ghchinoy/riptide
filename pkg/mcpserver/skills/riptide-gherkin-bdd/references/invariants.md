# 3-Layer Verification & CDP Invariant Reference

Riptide grades Gherkin `.feature` scenarios and `suite.json` runs across three independent verification layers persisted to `sessions/<id>/verification.json` (also readable via `riptide://sessions/{id}/verification`).

## Layer 1 — Continuous CDP Invariants (`chrome` driver)

Enabled by default for `.feature` runs (automatically skipped for `EnvironmentDesktop` drivers). Built-in checks:

- `no_uncaught_exceptions`: fails if Chrome emits any uncaught `Runtime.exceptionThrown`.
- `no_console_errors`: fails if the page logs `console.error`.
- `no_secret_leaks`: fails if any registered `{{secret:NAME}}` plaintext appears in console, DOM, or log output.

### Declarative Temporal JS Predicates (`suite.json`)

```json
"invariants": {
  "enabled": true,
  "no_uncaught_exceptions": true,
  "no_console_errors": true,
  "predicates": [
    {
      "name": "no_horizontal_overflow",
      "kind": "always",
      "js_expr": "document.documentElement.scrollWidth <= window.innerWidth + 1"
    },
    {
      "name": "status_banner_visible",
      "kind": "eventually",
      "js_expr": "Boolean(document.querySelector('[data-status=ready]'))",
      "within_turns": 6
    }
  ]
}
```

- `always`: must evaluate truthy on **every** turn.
- `eventually`: must evaluate truthy on at least one turn (and by `within_turns` if `> 0`).

## Layer 2 — Deterministic Action Trace Assertions (`suite.json`)

Evaluated post-run over `session.log` without LLM calls:

- `expected_outcomes`: allowlist of terminal outcomes (`goal_achieved`, `safety_denied`, `prompt_injection`, `max_turns`).
- `required_tools` / `forbidden_tools` / `allowed_tools_only`: assert tool usage (e.g., require `webmcp_execute_tool` or forbid raw `click` on WebMCP-only flows).
- `forbidden_log_substrings`: assert attacker URLs, canary strings, or error banners never appeared.

## Layer 3 — Multi-Keyframe `Then` Verification Oracle

Zero-tool structured verification grades every `Then` (and trailing `And`/`But`) step against up to **4 chronological keyframes** (`baseline` → intermediate mutations → `final` screenshots/AXT) plus Layer 1 invariant telemetry:

- **`pass`:** Observable evidence directly confirms the `Then` assertion.
- **`fail`:** Evidence contradicts the assertion or required state is absent.
- **`unverifiable`:** Assertion cannot be verified from browser screenshots/AXT/telemetry (e.g., private backend database writes). Write `Then` steps around observable DOM, visual, URL, or tool-output evidence to maximize deterministic grading.
