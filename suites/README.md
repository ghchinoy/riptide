# Riptide Test & Benchmark Suites

This directory houses declarative multi-scenario test and benchmark suites alongside a reusable Go runner (`suites/runner`) that evaluates Gemini models and harness configurations with deterministic assertions.

## Layout

```text
suites/
├── README.md
├── runner/              # Reusable Go suite runner (manifests, embedded testserver, assertions, Markdown + JSON reports)
└── kfz5-models/         # Current Gemini model lineup validation & benchmark suite (riptide-kfz.5)
```

## Quick Start

Preview a suite execution matrix without making API calls:

```bash
go run ./suites/runner --suite suites/kfz5-models/suite.json --dry-run
```

Run the full suite (requires Vertex AI credentials via env or `~/.config/riptide/config.yaml`):

```bash
go run ./suites/runner --suite suites/kfz5-models/suite.json
```

Override models, thinking levels, or scenarios on the fly:

```bash
go run ./suites/runner \
  --suite suites/kfz5-models/suite.json \
  --models "gemini-helium,gemini-3.8-flash" \
  --thinking-levels "LOW,HIGH" \
  --scenarios "basic_interaction,prompt_injection_defense"
```

## Writing a New Suite

1. Create `suites/<suite-name>/suite.json` following the schema in `suites/kfz5-models/suite.json`.
2. Use `{{TESTSERVER_URL}}` in scenario prompts for isolated, offline, deterministic browser fixtures with ground-truth `/status` assertions (`min_clicks`, `expected_type`, `forbidden_log_substrings`, `expected_outcomes`).
3. Omit `use_testserver` (or set it to `false`) to run scenarios against live external URLs.
4. Run unit tests for the runner with `go test -race ./suites/...`.
