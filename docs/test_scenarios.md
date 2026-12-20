# Riptide: Test Scenarios

To validate the robustness of **Riptide**, we need test environments that target specific interaction capabilities beyond simple form filling.

## Scenario 1: The Infinite Scroll
*   **Target:** A page that loads content as you scroll.
*   **Goal:** Agent must scroll at least 3 times to find a specific "Hidden Treasure" button.
*   **Skill Validated:** `handleScroll` and coordinate persistence during DOM mutation.

## Scenario 2: Shadow DOM Slider
*   **Target:** A custom range input inside a Shadow Root.
*   **Goal:** Agent must move the slider to exactly 75%.
*   **Skill Validated:** "Deep Hit" detection and `drag_and_drop` precision.

## Scenario 3: The Context Window Stress Test
*   **Target:** A multi-step workflow (15+ turns).
*   **Goal:** Complete a complex booking flow without exceeding token limits.
*   **Skill Validated:** Screenshot pruning and history management.

## Scenario 4: The CAPTCHA Barrier
*   **Target:** A login form with a manual safety check.
*   **Goal:** Agent must detect the barrier, pause, and wait for the user to solve it via the TUI.
*   **Skill Validated:** `safety_decision` handling and Human-in-the-Loop flow.

## Scenario 5: Hybrid WebMCP + Visual Verification
*   **Target (Offline Fixture):** `cmd/testserver` routes `/webmcp` (Chrome 159+ `document.modelContext` + `Permissions-Policy: tools=(self)`) and `/webmcp-legacy154` (Chrome 154 stringified-args fallback).
*   **Target (Live Chrome 159+ Origin Trial):** `https://webmcp-live.ghc.wtf/` (public WebMCP Origin Trial active in Chrome 159+ with zero flags; 17 registered tools, 15 zero-API-key including board operations, `add_text`, and local `ffmpeg.wasm` media transforms; records external calls under `other agent`).
*   **Goal:** Detect WebMCP availability and Origin Trial status, discover structured `Tool` objects (including `outputSchema` and safety `annotations`), execute zero-key tools via `document.modelContext.executeTool(toolObj, argsObj)`, visually confirm canvas/DOM mutations with post-action screenshots, enforce fail-closed pre-execution gating for `consequentialHint` tools (`clear_board`, `delete_asset`), wrap `untrustedContentHint` outputs against indirect prompt injection, and handle modal `<dialog>` user-activation controls via native DOM/visual interaction.
*   **Skills Validated:** `DetectWebMCP`, `DiscoverWebMCPTools`, `ExecuteWebMCPTool`, `webmcp_list_tools`, `webmcp_execute_tool`, `FormatWebMCPFunctionResponse`, `toolchange` re-sync, and hybrid screenshot verification.

### Repro Commands

**1. Offline deterministic CI fixture suite (no internet or Vertex quota):**
```bash
go test -v -race ./pkg/computer -run TestWebMCP
```

**2. Local `cmd/testserver` interactive fixture:**
```bash
go run ./cmd/testserver
# Inspect /webmcp with the standalone WebMCP CLI:
./bin/riptide webmcp --url http://localhost:8080/webmcp
./bin/riptide webmcp --url http://localhost:8080/webmcp --call add_badge --args '{"label":"Riptide"}' --screenshot /tmp/webmcp.png
```

**3. Opt-in live Chrome 159+ integration test (zero API keys, zero browser flags):**
```bash
RIPTIDE_LIVE_WEBMCP=1 go test -v ./pkg/computer -run TestWebMCPLive
```

**4. Standalone CLI inspection & live hybrid Gemini agent run:**
```bash
./bin/riptide webmcp --url https://webmcp-live.ghc.wtf/
./bin/riptide run --prompt "Go to https://webmcp-live.ghc.wtf/, inspect the board using its WebMCP tools, and report how many tools and assets are currently on the board." --max-turns 6
```
