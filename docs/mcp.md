# Riptide MCP Server Setup Guide

Riptide includes a built-in **Model Context Protocol (MCP)** server (`riptide mcp`) powered by the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`) over `stdio`. Registering `riptide mcp` with your coding agent lets it inspect recorded Riptide sessions, discover and invoke Chrome 159+ WebMCP page tools, drive live Chrome tabs step-by-step with PNG screenshots, or launch full Gemini / Gherkin behavioral sessions.

> **Prerequisite:** Install Riptide v0.4.0+ via Homebrew (`brew install ghchinoy/tap/riptide`) or from source (`make build-agent`), and ensure Chrome/Chromium is installed locally.
>
> *Mode B (`browser_*`), `riptide_webmcp_*`, and `riptide_sessions_*` work with **zero Google Cloud credentials**. Only `riptide_run` requires `GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION=global`.*

---

## Choosing a Tool Mode (`--mode`)

| Flag | Tools Exposed | Recommended When |
| :--- | :--- | :--- |
| `--mode full` *(default)* | **10 tools** (Mode A + Mode B) + `riptide://` Resources + Prompts | General-purpose agent setup — inspect sessions, call WebMCP tools, drive Chrome directly, or launch autonomous runs and suites. |
| `--mode orchestrator` | **6 tools** (`riptide_sessions_list`, `riptide_session_get`, `riptide_webmcp_list`, `riptide_webmcp_call`, `riptide_run`, `riptide_test`) + Resources + Prompts | You want the host agent to delegate multi-step browser/desktop/Gherkin tasks to Riptide or triage recorded runs without low-level click tools. |
| `--mode driver` | **4 tools** (`browser_open`, `browser_observe`, `browser_act`, `browser_close`) | You want the host agent itself (e.g., Antigravity, Claude Code) to drive Chrome + WebMCP turn-by-turn with PNG `ImageContent` and `capture_id` staleness checks. |

All diagnostic logs are redirected to `stderr` so `stdout` stays pure JSON-RPC.

---

## Client Installation & Registration

### 1. Antigravity CLI (`agy`)

Use `agy mcp add` to register Riptide globally in **`~/.gemini/config/mcp_config.json`**:

```bash
# If riptide is installed on PATH (Homebrew or `make install`)
agy mcp add riptide "$(command -v riptide)" mcp

# From a source checkout (no PATH install required; rebuilds via `make build-agent` take effect automatically)
make build-agent
agy mcp add riptide "$PWD/bin/riptide" mcp

# Or use the Makefile helper (builds bin/riptide and forwards GOOGLE_CLOUD_PROJECT/LOCATION if set)
make mcp-install-agy

# Pass flags like --mode or --sessions-dir after `--`
agy mcp add riptide -- "$PWD/bin/riptide" mcp --mode driver

# Include Vertex AI env vars if you plan to call `riptide_run`
agy mcp add \
  --env GOOGLE_CLOUD_PROJECT=your-gcp-project \
  --env GOOGLE_CLOUD_LOCATION=global \
  riptide -- "$PWD/bin/riptide" mcp --sessions-dir "$HOME/riptide-sessions"

# Verify registration
agy mcp list
```

> **Notes:**
> - In `agy mcp add`, `--env` flags must appear **before** the server name (`riptide`), and `--` must appear before the executable whenever Riptide arguments start with `-` (such as `--mode` or `--sessions-dir`).
> - `agy` CLI stores global MCP servers in `~/.gemini/config/mcp_config.json` (while Antigravity App/IDE uses `~/.gemini/antigravity/mcp_config.json`).
> - For automated coding agents running in sandboxed terminals, `agy mcp add` / `agy mcp list` access `~/.gemini/config/mcp_config.json` outside the workspace and require unsandboxed execution.
> - `agy` spawns `riptide mcp` with the active workspace as its working directory and inherits exported shell environment variables (such as `GEMINI_API_KEY` for `secret_envs`). If you want sessions stored in one shared location across workspaces, pass an absolute `--sessions-dir`.

### 2. Antigravity App / IDE (`mcp_config.json`)

Open **MCP Servers → Manage MCP Servers → View raw config** (or edit `~/.gemini/antigravity/mcp_config.json` directly) and add:

```json
{
  "mcpServers": {
    "riptide": {
      "command": "/opt/homebrew/bin/riptide",
      "args": ["mcp", "--mode", "full"],
      "env": {
        "GOOGLE_CLOUD_PROJECT": "your-gcp-project",
        "GOOGLE_CLOUD_LOCATION": "global"
      }
    }
  }
}
```

*(On Intel macOS or Linux, replace `/opt/homebrew/bin/riptide` with the output of `command -v riptide`, e.g., `/usr/local/bin/riptide`.)*

### 3. Claude Code

```bash
# User-scoped stdio server
claude mcp add --transport stdio --scope user riptide -- "$(command -v riptide)" mcp

# With Vertex AI env vars for riptide_run
claude mcp add --transport stdio --scope user \
  -e GOOGLE_CLOUD_PROJECT=your-gcp-project \
  -e GOOGLE_CLOUD_LOCATION=global \
  riptide -- "$(command -v riptide)" mcp --mode full

# Verify
claude mcp list
```

Or add to `.mcp.json` (project-scoped) or `~/.claude.json`:

```json
{
  "mcpServers": {
    "riptide": {
      "command": "riptide",
      "args": ["mcp"]
    }
  }
}
```

### 4. Gemini CLI

```bash
# Register globally (~/.gemini/settings.json)
gemini mcp add riptide "$(command -v riptide)" mcp

# Or pass flags after `--`
gemini mcp add \
  -e GOOGLE_CLOUD_PROJECT=your-gcp-project \
  -e GOOGLE_CLOUD_LOCATION=global \
  riptide -- "$(command -v riptide)" mcp --mode full

# Verify
gemini mcp list
```

Or add to `~/.gemini/settings.json` (or workspace `.gemini/settings.json`):

```json
{
  "mcpServers": {
    "riptide": {
      "command": "riptide",
      "args": ["mcp"],
      "env": {
        "GOOGLE_CLOUD_PROJECT": "your-gcp-project",
        "GOOGLE_CLOUD_LOCATION": "global"
      }
    }
  }
}
```

### 5. Cursor

Add to `~/.cursor/mcp.json` (global) or `.cursor/mcp.json` (workspace):

```json
{
  "mcpServers": {
    "riptide": {
      "command": "/opt/homebrew/bin/riptide",
      "args": ["mcp"],
      "env": {
        "GOOGLE_CLOUD_PROJECT": "your-gcp-project",
        "GOOGLE_CLOUD_LOCATION": "global"
      }
    }
  }
}
```

### 6. OpenAI Codex CLI

```bash
codex mcp add riptide -- "$(command -v riptide)" mcp
```

Or add to `~/.codex/config.toml`:

```toml
[mcp_servers.riptide]
command = "/opt/homebrew/bin/riptide"
args = ["mcp"]

[mcp_servers.riptide.env]
GOOGLE_CLOUD_PROJECT = "your-gcp-project"
GOOGLE_CLOUD_LOCATION = "global"
```

---

## Tool Reference

### Mode A — Orchestration & Inspection

| Tool | Read-Only | Key Parameters | Returns |
| :--- | :---: | :--- | :--- |
| `riptide_sessions_list` | Yes | `limit`, `status` (`active`\|`finished`), `webmcp_only` | Session summaries (`id`, `model`, `turn_count`, `webmcp_count`, `alert_count`, `has_gif`, `has_video`) |
| `riptide_session_get` | Yes | `session_id`, `include_logs` | Parsed turns, token/latency telemetry, WebMCP events, alerts, and `verification.json` 3-layer verdicts |
| `riptide_webmcp_list` | Yes | `url` *or* `attach_url` (`tab_id`, `tab_url_match`), `include_debugging` | `WebMCPDiagnostics` (`document.modelContext`, `Permissions-Policy`, CDP Origin Trials) + discovered tools |
| `riptide_webmcp_call` | No | `url` *or* `attach_url`, `tool_name`, `args`, `allow_consequential`, `include_screenshot` | Structured WebMCP execution result + post-action PNG `ImageContent` |
| `riptide_run` | No | `prompt` *or* `feature` (`scenario`, `tags`), `driver` (`chrome`\|`macos`\|`cua`\|`mcp`), `driver_cmd`, `target_app`, `model`, `max_turns`, `video`, `gif`, `invariants`, `verify`, `secret_files`, `secret_envs`, `async` | `session_id`, `session_dir`, `status` (`finished`\|`running`), `turns`, `has_video`/`has_gif`, and 3-layer `verification` verdict (emits per-turn MCP `notifications/progress` when `progressToken` is supplied) |
| `riptide_test` | No | `target` (`suite.json`, `.feature`, or dir), `tags`, `scenarios`, `models`, `thinking_levels`, `max_turns`, `driver`, `driver_cmd`, `target_app`, `video`, `gif`, `format` (`json`\|`markdown`\|`junit`\|`all`), `dry_run` | Expanded `planned_cases` (when `dry_run: true`) or structured `SuiteReport` with per-case Layer 1/2/3 verdicts plus optional Markdown and JUnit XML summaries |

### MCP Resources & Prompts

- **Session Artifact Resource Templates (`riptide://`):**
  - `riptide://sessions/{id}/verification` (`application/json`) — 3-layer `verification.json`
  - `riptide://sessions/{id}/log` (`text/plain`) — recorded `session.log`
  - `riptide://sessions/{id}/screenshots/{turn}` (`image/png` binary blob) — turn screenshot (`turn_<turn>_post.png`)
- **Reusable MCP Prompts:**
  - `audit-page` (`url`, optional `focus`) — visual, AXT, contrast, and Shadow DOM layout audit workflow
  - `inspect-webmcp` (`url` or `attach_url`) — zero-Vertex WebMCP diagnostics and safe-vs-consequential tool classification
  - `run-gherkin` (`feature`, optional `tags`) — 3-layer Gherkin execution and verdict triage workflow

### Mode B — Stateful Browser & WebMCP Driver

| Tool | Read-Only | Key Parameters | Returns |
| :--- | :---: | :--- | :--- |
| `browser_open` | No | `url`, `attach_url`, `width`, `height`, `show_browser`, `include_axt`, `include_screenshot`, `webmcp_tools_mode` (`on_change`\|`full`\|`names`\|`none`), `secret_files`, `secret_envs` | `handle_id`, `capture_id`, `url`, `title`, `webmcp_tools` (full on initial open), optional `ax_tree`, and initial PNG `ImageContent` |
| `browser_observe` | Yes | `handle_id`, `include_axt`, `include_screenshot`, `webmcp_tools_mode` | Fresh `capture_id`, `url`, `title`, `webmcp_tool_names` (or full `webmcp_tools` on change), optional `ax_tree`, and PNG `ImageContent` |
| `browser_act` | No | `handle_id`, `action`, `args`, `expected_capture_id`, `allow_consequential`, `include_axt`, `include_screenshot`, `webmcp_tools_mode` | `action_result` + updated snapshot (`capture_id`, compact `webmcp_tool_names` when unchanged) + post-action PNG `ImageContent` |
| `browser_close` | No | `handle_id` | Closes managed Chrome handle or cleanly detaches from an attached Chrome tab |

> **Compact Snapshots (`webmcp_tools_mode`):** By default (`on_change`), `browser_open` returns full `webmcp_tools` schemas while subsequent `browser_observe` and `browser_act` calls return compact `webmcp_tool_names` + `webmcp_revision` whenever the tool catalog is unchanged (re-emitting full schemas automatically on navigation or `toolchange`). Pass `webmcp_tools_mode: "full"` to force full schemas, `"names"` for names only, or `"none"` to skip discovery.

#### `browser_act` Action Arguments Reference

All visual coordinates are normalized to `0–1000` (mapped to the handle's viewport):

| Action | `args` Shape |
| :--- | :--- |
| `click`, `double_click`, `right_click`, `middle_click`, `hover`, `get_computed_style` | `{"x": 580, "y": 108}` |
| `type` | `{"text": "hello", "x": 200, "y": 108, "clear_before_typing": false, "press_enter": false}` *(coordinates optional if target is already focused; supports `{{secret:NAME}}` and Shadow DOM)* |
| `press_key`, `hotkey` | `{"key": "Enter"}` or `{"key": "ctrl+a"}` |
| `scroll` | `{"direction": "down", "magnitude": 500}` or `{"delta_x": 0, "delta_y": 500}` |
| `drag_and_drop` | `{"x": 100, "y": 200, "destination_x": 400, "destination_y": 200}` |
| `navigate` | `{"url": "https://example.com"}` |
| `wait` | `{"seconds": 1.5}` |
| `go_back`, `go_forward`, `get_page_layout`, `webmcp_list_tools` | `{}` |
| `webmcp_execute_tool` | `{"name": "describe_board", "args": {}}` |

---

## CLI → MCP Recipes

### Mode A: Running a Gherkin Behavioral Scenario (`riptide_run`)

CLI command:
```bash
./bin/riptide run \
  --feature suites/webmcp-live/webmcp-studio.feature \
  --tags "@creative" \
  --secret-env GEMINI_API_KEY \
  --allow-consequential-webmcp \
  --max-turns 25
```

Equivalent `riptide_run` MCP tool call:
```json
{
  "feature": "/abs/path/to/riptide/suites/webmcp-live/webmcp-studio.feature",
  "tags": "@creative",
  "secret_envs": ["GEMINI_API_KEY"],
  "allow_consequential_webmcp": true,
  "max_turns": 25
}
```

> **Path & Secret Notes:**
> - Relative `feature` and `--sessions-dir` paths resolve against the MCP server's working directory (typically the active workspace in `agy`). Use an **absolute path** for `feature` when invoking from another repository.
> - `secret_envs` reads environment variables from the `riptide mcp` process (inherited from the shell that started your MCP client). If your MCP client launches without shell env inheritance, prefer `secret_files: ["GEMINI_API_KEY=/path/to/keyfile"]`.

### Mode B: Stateful Browser + Secret Entry + WebMCP Flow

1. Open with a secret reference:
   ```json
   {"url": "https://webmcp-live.ghc.wtf/", "secret_envs": ["GEMINI_API_KEY"]}
   ```
2. Type the secret into a Shadow DOM / standard input without exposing raw bytes to the model:
   ```json
   {
     "handle_id": "<handle_id>",
     "expected_capture_id": "cap-1",
     "action": "type",
     "args": {"x": 200, "y": 108, "text": "{{secret:GEMINI_API_KEY}}"}
   }
   ```
3. Invoke a WebMCP page tool:
   ```json
   {
     "handle_id": "<handle_id>",
     "expected_capture_id": "cap-2",
     "action": "webmcp_execute_tool",
     "args": {"name": "describe_board", "args": {}}
   }
   ```
4. Always close the handle when finished:
   ```json
   {"handle_id": "<handle_id>"}
   ```

---

## Security & Operational Best Practices

1. **Pass secrets by reference, never inline:** Use `secret_files` (`["API_KEY=/path/to/key.txt"]`) or `secret_envs` (`["API_KEY=GEMINI_API_KEY"]`) on `riptide_run` and `browser_open`, then reference `{{secret:API_KEY}}` in prompts or `browser_act` arguments. Riptide substitutes the raw value inside Chrome at the last millisecond and scrubs every byte from logs and MCP tool responses.
2. **Consequential WebMCP tools fail closed:** Tools annotated with `consequentialHint: true` (such as `clear_board` or `delete_asset`) are rejected by default in both `riptide_webmcp_call` and `browser_act`. Pass `allow_consequential: true` only when the user explicitly approves the destructive action.
3. **Guard against stale clicks with `expected_capture_id`:** Pass the `capture_id` returned by `browser_open` or `browser_observe` into `browser_act.expected_capture_id` so concurrent mutations reject cleanly instead of clicking moved UI elements.
4. **Long-running `riptide_run` sessions (`notifications/progress`, `async`, & timeouts):**
   - When the MCP client sends a `progressToken`, `riptide_run` automatically emits per-turn `notifications/progress` frames (`Turn X/Y`, tool calls, verification milestones — all secret-redacted) to keep client timeouts alive.
   - For multi-minute 20–30+ turn runs on clients with strict 60s tool timeouts, either set `MCP_SERVER_REQUEST_TIMEOUT` / `MCP_REQUEST_MAX_TOTAL_TIMEOUT` (e.g. `240000` ms) in your client's `mcp_config.json` `env`, or pass `"async": true` to `riptide_run` (returns `session_id` with `status: "running"` immediately; poll `riptide_session_get` until `run_status` transitions to `"finished"` or `"failed"`).
5. **Quick `stdio` smoke check:**
   ```bash
   (printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"smoke","version":"1.0"}}}\n{"jsonrpc":"2.0","method":"notifications/initialized"}\n{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}\n'; sleep 0.5) | riptide mcp
   ```

See [docs/mcp_and_driver_adr.md](mcp_and_driver_adr.md) for the full MCP & Pluggable Desktop Driver architecture (including `--driver cua` and `--driver macos`).

---

## Remote HTTP Transport, Embedded Skills & OAuth Scopes (`mcpkit`)

Riptide's MCP server builds on [`github.com/ghchinoy/mcpkit`](https://github.com/ghchinoy/mcpkit) for production telemetry, SEP-2640 Agent Skills, dual-transport HTTP serving, and OAuth scope gating:

### 1. Embedded SEP-2640 Agent Skills (`skills/list`, `skills/get`, `skill://`)
Four canonical skills are embedded into the `riptide` binary via `//go:embed` and advertised under the `io.modelcontextprotocol/skills` extension (`directoryRead: true`) across both `stdio` and `http` transports:
* `skill://riptide-webmcp/SKILL.md`
* `skill://riptide-gherkin-bdd/SKILL.md`
* `skill://riptide-browser-driver/SKILL.md`
* `skill://riptide-desktop-automation/SKILL.md`

### 2. Dual-Transport HTTP MCP Mode (`--transport http`)
Start Riptide as a dual-transport HTTP MCP server mounting Streamable HTTP (`/mcp`), legacy SSE fallback (`/sse`), and `/healthz` with `WriteTimeout: 0`, `netsec.MaxBodyBytes`, `netsec.IPRateLimiter`, and `http.CrossOriginProtection`:

```bash
# Loopback Mode A (stateless-safe default for HTTP)
riptide mcp --transport http --listen 127.0.0.1:8084

# Single-replica HTTP with Mode B browser handles bounded by cap + idle TTL
riptide mcp --transport http --listen :8084 --mode full \
  --trusted-proxy-hops 1 \
  --max-browser-handles 8 \
  --browser-idle-ttl 15m
```

### 3. Optional OAuth Scope Gating (`--require-scopes`)
When deploying behind an OAuth 2.1 bearer token verifier (`HTTPConfig.TokenVerifier` via `go-sdk/auth.RequireBearerToken`) or `--require-scopes`:
* **`riptide:read`** — authorizes read-only tools (`riptide_sessions_list`, `riptide_session_get`, `riptide_webmcp_list`, `browser_observe`).
* **`riptide:exec`** — authorizes execution/mutating tools (`riptide_run`, `riptide_test`, `riptide_webmcp_call`, `browser_open`, `browser_act`, `browser_close`).
* Local `stdio` sessions bypass OAuth scope checks automatically.
