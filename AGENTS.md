# Agent Instructions

This project uses **bd** (beads) for issue tracking. Run `bd onboard` to get started, `bd prime` for full workflow context.

## Project Structure
*   **Root:** `main.go` for entry point CLI logic.
*   **Packages:** `pkg/` for reusable logic.
    *   `pkg/computer`: Core agent logic (`Run`) and tool execution (`Execute`).
*   **Testing:** `cmd/testserver` for a local HTML server to validate browser interactions without external dependencies.

## Go Conventions
*   **GenAI SDK:** Use `google.golang.org/genai`.
    *   **Computer Use:** This model uses specific tool definitions (`ComputerUse`). Ensure `FunctionCall` handling is robust.
    *   **Hybrid Tool Schema:** When extending the agent with custom capabilities, inject them as standard `genai.FunctionDeclaration` objects alongside the managed `ComputerUse` tool.
    *   **Safety:** Always check for and acknowledge `safety_decision` arguments in tool calls.
*   **Chromedp:**
    *   Use a shared context for the session.
    *   Always handle errors (e.g., element not found).
    *   Use `chromedp.Sleep` sparingly; prefer waiting for events/visibility if possible, though Computer Use often requires "blind" interaction based on coordinates.
*   **Logging:**
    *   Log all major turns and tool calls.
    *   **Truncate** large data blobs (like base64 images) in logs using regex to keep output readable.

## Testing & Verification
*   **Unit Tests:** Write tests for `pkg/computer/executor.go` to verify coordinate denormalization and action mapping.
*   **Integration Tests:** Use `cmd/testserver` for reliable, offline testing of form inputs and clicks. This is a first-class citizen for simulating complex DOM behaviors (delayed elements, scrolling).
*   **Visual Logs:** Always support a `-gif` flag to generate visual proof of the session using `ffmpeg`.

## Reliability Patterns
*   **Context Isolation:** Never inherit timeouts from initialization into the main loop. Always create fresh child contexts with specific timeouts for each `chromedp.Run`.
*   **Viewport Stability:** Prefer a larger default viewport (e.g., 1280x1024) to reduce the likelihood of elements being pushed "below the fold" or into complex overflow containers.
*   **Hallucination Defense:** The model will occasionally hallucinate tools. Never return a `FunctionResponse` for an unknown tool, as this triggers a 400 Invalid Argument error from Vertex AI. Instead, use an Alias Mapper to reroute common mistakes, or safely reject the call by popping the hallucination from the history array and injecting a synthetic correction prompt.
*   **Interaction Fallbacks:**
    *   Use "Deep" element detection to penetrate Shadow DOM (found in many modern UI frameworks).
    *   Combine physical mouse events with JS `focus()` and `scrollIntoView({block: "center"})` to ensure the target is ready for interaction.
*   **TUI Event Handling:** Ensure the TUI maintains a history of "thinking" events. Models often emit multiple thoughts per turn, and overwriting a single string leads to loss of reasoning context. Crucially, always ensure terminal states (like `EventError`) explicitly toggle `m.finished = true` to prevent the UI from hanging on a spinner.

## Lessons Learned
*   **Coordinate Systems:** Gemini Computer Use outputs normalized (0-1000) coordinates. These *must* be denormalized to the browser's viewport size (e.g., 1024x768) before passing to `chromedp`.
*   **CDP Mouse Tracking:** Simulating mouse events via CDP (`chromedp.MouseClickXY` or `input.DispatchMouseEvent`) does *not* reliably trigger DOM `mousemove` event listeners in a headless context. To return data for tools like `cursor_position`, state must be tracked at the Go/Executor level rather than relying on injected JS listeners.
*   **Interaction Loop:** The model often expects to see the result of its action. Capturing a screenshot *immediately* after an action (and potentially a short sleep) is critical for the next turn.
*   **Context Management:** Crucial: Do not inherit timeouts from initialization (pre-flight) into the long-lived session context. This leads to `context canceled` errors during API calls.
*   **Coordinate Re-normalization:** When adding tools that *return* spatial data to the LLM (e.g. `cursor_position`), remember that the LLM only understands the normalized 0-1000 coordinate system. Any underlying browser data extracted in absolute pixels must be re-normalized to this scale before being returned.
*   **Fixture-Based Testing:** When testing DOM-dependent logic in the `computer` package, avoid pure unit tests. Always use the `cmd/testserver` to serve a literal HTML fixture to ensure your Go code interfaces with a genuine browser environment accurately.
*   **Observability:** For headless debugging, the TUI must provide toggles for:
    *   **Logs (l):** Real-time session logs.
    *   **JSON (j):** Truncated model responses (truncate base64).
    *   **History (h):** The full request history sent to the model.
*   **Screenshot Reliability:** Initial screenshots can be blank if the renderer hasn't warmed up; add a 1s delay and `WaitReady("body")` checks.

## Frontend Development (Session Viewer)
The frontend is a **Lit (TypeScript) + Vite** application located in `frontend/`.

*   **Build Command:** `./run_viewer.sh` (Builds frontend -> Starts backend).
*   **Routing Architecture:**
    *   **Backend:** `main.go` serves `/api/v1/*` (API) and `/assets/*` (Static).
    *   **SPA Fallback:** All other routes (e.g., `/sessions/:id`) **must** fall through to `index.html` to allow client-side routing.
*   **TypeScript Config:**
    *   **Critical:** `tsconfig.json` must include `"useDefineForClassFields": false`. This is required for Lit decorators (`@state`, `@property`) to function correctly.
*   **Data Handling:**
    *   **Serialization:** Avoid `JSON.stringify(this.location)` in debug output, as Router objects often contain circular references. Use `this.location.params`.

## Troubleshooting & Interaction

*   **Visual & Structural Awareness:** Use `get_page_layout` to obtain a text-based map of interactive elements if the screenshot is ambiguous or if elements are off-screen.
*   **Precision Verification:** Use `get_computed_style` to verify exact states (e.g., slider values, colors, visibility) that are hard to confirm via screenshot alone.
*   **Audit Mode:** When running with `--mode audit`, focus on structural and visual health violations (contrast, overflow).
*   **Full-Page Context:** If an interaction fails below the fold, check the `turn_N_full.png` screenshot in the session directory to see if the element was misaligned or moved.
*   **Viewport Stability:** Be aware that some sites auto-scroll or resize on interaction. If the agent is stuck in a scroll loop, suggest using specific `click_at` coordinates on a non-moving anchor first.

## Operational Persistence & Backend Debugging

When managing background processes (like the Session Viewer backend):

*   **Port Management:** Before starting a server, check for existing occupants: `lsof -i :<port>`.
*   **Background Persistence:** Use `nohup` and log redirection to ensure the process survives shell detachment:
    `nohup ./binary > process.log 2>&1 &`
*   **Verification:** Verify health after a short delay to catch immediate crashes:
    1.  `ps aux | grep binary`
    2.  `curl -v http://localhost:<port>/api/v1/sessions` (Check a known endpoint)
*   **Lifecycle Management:** Always `pkill <binary> || true` before rebuilding to avoid "address already in use" errors.
*   **Log Integrity:** Ensure log outputs intended for parsing are sanitized (e.g., strip trailing `<nil>` from Go's `%+v` output) to prevent UI or regex parsing errors.

## Meta-Testing & UI Verification

*   **Dogfooding:** Use Riptide itself to verify the Session Viewer UI. An agent should be able to:
    1.  Navigate to `http://localhost:8083`.
    2.  Verify the sidebar list is populated.
    3.  Click a session and confirm logs/images render correctly.
*   **Path Consistency:** Always verify that API prefixes (e.g., `/api/v1/`) are consistent between the backend router and frontend fetch calls.

### Web Application Debugging
*   **SPA Routing:** When serving a Single Page App from Go, verify that deep links (e.g., `/sessions/123`) do not return 404s. Ensure the backend has a "NotFound" handler that serves `index.html`.
*   **Console Hygiene:** When a UI "fails to load," checking the browser console is priority #1. Look for:
    *   **404s:** Mismatched API paths (`/sessions` vs `/api/v1/sessions`).
    *   **JS Errors:** "Circular structure to JSON" or "DefineForClassFields" errors (indicative of TS config mismatch).

## Git & Remote Access

*   **SSH is blocked in this environment.** `git push` via SSH will hang indefinitely. Always switch to HTTPS before pushing, then restore:
    ```bash
    git remote set-url origin https://github.com/ghchinoy/riptide.git
    git push origin <branch>
    git remote set-url origin git@github.com:ghchinoy/riptide.git
    ```
*   **`gh pr create` may fail** with PAT scope restrictions. Fallback: merge directly into main with `git merge --no-ff <branch>` from the main worktree, then push.
*   **Worktrees for parallel work** — use `git worktree add ../<dir> -b <branch>` when another agent may be modifying the same files. Worktrees share the parent repo's remote config, so the HTTPS swap above applies from either worktree.

## SDK & Dependency Inspection

*   **Check the module cache, not docs.** To understand what types/fields a Go SDK version exposes (e.g., new `ThinkingConfig` fields, `ComputerUse.Environment`), grep the downloaded module source directly — it's faster and more accurate than web docs which may lag:
    ```bash
    grep -A10 "TypeName" $(go env GOPATH)/pkg/mod/google.golang.org/genai@vX.Y.Z/types.go
    ```
*   **Check latest SDK version** before starting any model-related work:
    ```bash
    go list -m -versions google.golang.org/genai | tr ' ' '\n' | tail -5
    ```

## Image Generation & Conversion

*   **NanoBanana MCP** generates PNG images to a local `output_directory`. Name the file deliberately in the prompt; the tool returns the saved path.
*   **Convert PNG→WebP** using `cwebp` (not `ffmpeg` — `libwebp` encoder is often absent):
    ```bash
    cwebp input.png -o output.webp -q 90
    ```

## Research & Terminology

*   **Don't limit research to Google/Cloud docs.** For current AI/ML terminology and concepts, arXiv is often more up-to-date and precise. A search like `arxiv.org/search/?query=agent+harness+llm&searchtype=all` will surface the latest papers using terms as they are actually being defined in the field.
*   **For genai model capability research**, the Google reference implementation repo (`github.com/google-gemini/computer-use-preview`) will often reflect the current recommended model name and patterns faster than documentation pages.


## Changelog Generation

To generate `CHANGELOG.md` from closed tasks:
```bash
bd list --status closed --json | jq -r 'sort_by(.closed_at) | reverse | map(select(.closed_at != null)) | group_by(.closed_at[0:10]) | reverse | .[] | "## " + (.[0].closed_at[0:10]) + "\n" + (map("- " + .title + " (" + .id + ")") | join("\n")) + "\n"' > CHANGELOG.md
```

<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:7510c1e2 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/SYNC_CONCEPTS.md for details and anti-patterns.

## Session Completion

**When ending a work session**, you MUST complete ALL steps below. Work is NOT complete until `git push` succeeds.

**MANDATORY WORKFLOW:**

1. **File issues for remaining work** - Create issues for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **PUSH TO REMOTE** - This is MANDATORY:
   ```bash
   git pull --rebase
   git push
   git status  # MUST show "up to date with origin"
   ```
5. **Clean up** - Clear stashes, prune remote branches
6. **Verify** - All changes committed AND pushed
7. **Hand off** - Provide context for next session

**CRITICAL RULES:**
- Work is NOT complete until `git push` succeeds
- NEVER stop before pushing - that leaves work stranded locally
- NEVER say "ready to push when you are" - YOU must push
- If push fails, resolve and retry until it succeeds
<!-- END BEADS INTEGRATION -->


<!-- headroom:rtk-instructions -->
# RTK (Rust Token Killer) - Token-Optimized Commands

When running shell commands, **always prefix with `rtk`**. This reduces context
usage by 60-90% with zero behavior change. If rtk has no filter for a command,
it passes through unchanged — so it is always safe to use.

## Key Commands
```bash
# Git (59-80% savings)
rtk git status          rtk git diff            rtk git log

# Files & Search (60-75% savings)
rtk ls <path>           rtk read <file>         rtk grep <pattern>
rtk find <pattern>      rtk diff <file>

# Test (90-99% savings) — shows failures only
rtk pytest tests/       rtk cargo test          rtk test <cmd>

# Build & Lint (80-90% savings) — shows errors only
rtk tsc                 rtk lint                rtk cargo build
rtk prettier --check    rtk mypy                rtk ruff check

# Analysis (70-90% savings)
rtk err <cmd>           rtk log <file>          rtk json <file>
rtk summary <cmd>       rtk deps                rtk env

# GitHub (26-87% savings)
rtk gh pr view <n>      rtk gh run list         rtk gh issue list

# Infrastructure (85% savings)
rtk docker ps           rtk kubectl get         rtk docker logs <c>

# Package managers (70-90% savings)
rtk pip list            rtk pnpm install        rtk npm run <script>
```

## Rules
- In command chains, prefix each segment: `rtk git add . && rtk git commit -m "msg"`
- For debugging, use raw command without rtk prefix
- `rtk proxy <cmd>` runs command without filtering but tracks usage
<!-- /headroom:rtk-instructions -->
