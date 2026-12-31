---
name: riptide-gherkin-bdd
description: Execute Gherkin .feature behavioral scenarios through Riptide MCP (riptide_run) with the 3-layer verification oracle (continuous CDP invariants, deterministic action trace, and structured Then verdicts) and triage results with riptide_session_get.
license: Apache-2.0
metadata:
  author: ghchinoy
  version: "1.0.0"
---

# Riptide Gherkin BDD Behavioral Testing

Use `riptide_run` with a `.feature` file whenever you want autonomous multi-turn verification graded by Riptide's 3-layer oracle.

## Running a Scenario

Call `riptide_run` with an absolute path to the `.feature` file (important when invoking from another workspace):

```json
{
  "feature": "/abs/path/to/suite.feature",
  "tags": "@creative",
  "secret_envs": ["GEMINI_API_KEY"],
  "allow_consequential_webmcp": true,
  "max_turns": 25
}
```

### Key Options
- `scenario` / `tags`: Narrow a `.feature` file to a single Cucumber scenario.
- `invariants`: Defaults to `true` for `.feature` runs (Layer 1 continuous CDP checks for uncaught JS exceptions, console errors, and secret leaks).
- `verify`: Defaults to `true` (Layer 3 zero-tool structured `Then` verification returning `pass`, `fail`, or `unverifiable` per `Then` step).
- `video` / `gif`: Set `true` to record `sessions/<id>/session.mp4` (CDP screencast) or `session.gif`.
- `async`: Set `true` on long 20–30+ turn runs to return `session_id` immediately with `status: "running"` and poll `riptide_session_get` until completion.

## Triaging Recorded Runs

1. Call `riptide_sessions_list` (optionally with `webmcp_only: true` or `status: "finished"`) to find recent runs.
2. Call `riptide_session_get` with `session_id` (and `include_logs: false` first to keep context compact) to inspect turns, alerts, WebMCP event counts, and `verification.json`.
3. Treat `unverifiable` `Then` steps honestly: they indicate assertions outside browser observability (such as backend server logs) rather than silent failures.

## Progressive Disclosure References

- Layer 1 CDP invariant predicate syntax (`always`/`eventually`), Layer 2 traces, and Layer 3 multi-keyframe `Then` authoring: [references/invariants.md](references/invariants.md)
