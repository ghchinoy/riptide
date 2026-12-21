# Riptide MCP Server Setup Guide

Riptide includes a built-in **Model Context Protocol (MCP)** server (`riptide mcp`) powered by the official Go MCP SDK (`github.com/modelcontextprotocol/go-sdk`) over `stdio`. Registering `riptide mcp` with your coding agent lets it inspect recorded Riptide sessions, discover and invoke Chrome 159+ WebMCP page tools, drive live Chrome tabs step-by-step with PNG screenshots, or launch full Gemini / Gherkin behavioral sessions.

> **Prerequisite:** Install Riptide v0.4.0+ via Homebrew (`brew install ghchinoy/tap/riptide`) or from source (`make build-agent`), and ensure Chrome/Chromium is installed locally.
>
> *Mode B (`browser_*`), `riptide_webmcp_*`, and `riptide_sessions_*` work with **zero Google Cloud credentials**. Only `riptide_run` requires `GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION=global`.*

---

## Choosing a Tool Mode (`--mode`)

| Flag | Tools Exposed | Recommended When |
| :--- | :--- | :--- |
| `--mode full` *(default)* | **9 tools** (Mode A + Mode B) | General-purpose agent setup — inspect sessions, call WebMCP tools, drive Chrome directly, or launch autonomous runs. |
| `--mode orchestrator` | **5 tools** (`riptide_sessions_list`, `riptide_session_get`, `riptide_webmcp_list`, `riptide_webmcp_call`, `riptide_run`) | You want the host agent to delegate multi-step browser/Gherkin tasks to Riptide or triage recorded runs without low-level click tools. |
| `--mode driver` | **4 tools** (`browser_open`, `browser_observe`, `browser_act`, `browser_close`) | You want the host agent itself (e.g., Antigravity, Claude Code) to drive Chrome + WebMCP turn-by-turn with PNG `ImageContent` and `capture_id` staleness checks. |

All diagnostic logs are redirected to `stderr` so `stdout` stays pure JSON-RPC.

---

## Client Installation & Registration

### 1. Antigravity CLI (`agy`)

Use `agy mcp add` to register Riptide globally (`~/.gemini/antigravity/mcp_config.json`):

```bash
# Default (full Mode A + Mode B)
agy mcp add riptide "$(command -v riptide)" mcp

# Pass flags like --mode or --sessions-dir after `--`
agy mcp add riptide -- "$(command -v riptide)" mcp --mode driver

# Include Vertex AI env vars if you plan to call `riptide_run`
agy mcp add \
  --env GOOGLE_CLOUD_PROJECT=your-gcp-project \
  --env GOOGLE_CLOUD_LOCATION=global \
  riptide -- "$(command -v riptide)" mcp --sessions-dir "$HOME/riptide-sessions"

# Verify registration
agy mcp list
```

> **Note:** In `agy mcp add`, `--env` flags must appear **before** the server name (`riptide`), and `--` must appear before the executable whenever Riptide arguments start with `-` (such as `--mode` or `--sessions-dir`).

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
| `riptide_run` | No | `prompt` *or* `feature` (`scenario`, `tags`), `model`, `max_turns`, `video`, `gif`, `invariants`, `verify`, `secret_files`, `secret_envs` | `session_id`, `session_dir`, `status`, `turns`, `has_video`/`has_gif`, and 3-layer `verification` verdict |

### Mode B — Stateful Browser & WebMCP Driver

| Tool | Read-Only | Key Parameters | Returns |
| :--- | :---: | :--- | :--- |
| `browser_open` | No | `url`, `attach_url`, `width`, `height`, `show_browser`, `include_axt`, `secret_files`, `secret_envs` | `handle_id`, `capture_id`, `url`, `title`, `webmcp_tools`, optional `ax_tree`, and initial PNG `ImageContent` |
| `browser_observe` | Yes | `handle_id`, `include_axt`, `include_screenshot` | Fresh `capture_id`, `url`, `title`, `webmcp_tools`, optional `ax_tree`, and PNG `ImageContent` |
| `browser_act` | No | `handle_id`, `action`, `args`, `expected_capture_id`, `allow_consequential`, `include_axt`, `include_screenshot` | `action_result` + updated snapshot (`capture_id`, `webmcp_tools`) + post-action PNG `ImageContent` |
| `browser_close` | No | `handle_id` | Closes managed Chrome handle or cleanly detaches from an attached tab |

---

## Security & Operational Best Practices

1. **Pass secrets by reference, never inline:** Use `secret_files` (`["API_KEY=/path/to/key.txt"]`) or `secret_envs` (`["API_KEY=GEMINI_API_KEY"]`) on `riptide_run` and `browser_open`, then reference `{{secret:API_KEY}}` in prompts or `browser_act` arguments. Riptide substitutes the raw value inside Chrome at the last millisecond and scrubs every byte from logs and MCP tool responses.
2. **Consequential WebMCP tools fail closed:** Tools annotated with `consequentialHint: true` (such as `clear_board` or `delete_asset`) are rejected by default in both `riptide_webmcp_call` and `browser_act`. Pass `allow_consequential: true` only when the user explicitly approves the destructive action.
3. **Guard against stale clicks with `expected_capture_id`:** Pass the `capture_id` returned by `browser_open` or `browser_observe` into `browser_act.expected_capture_id` so concurrent mutations reject cleanly instead of clicking moved UI elements.
4. **Quick `stdio` smoke check:**
   ```bash
   (printf '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"smoke","version":"1.0"}}}\n{"jsonrpc":"2.0","method":"notifications/initialized"}\n{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}\n'; sleep 0.5) | riptide mcp
   ```

See [docs/mcp_and_driver_adr.md](mcp_and_driver_adr.md) for the full MCP & Pluggable Desktop Driver architecture (including `--driver cua` and `--driver macos`).
