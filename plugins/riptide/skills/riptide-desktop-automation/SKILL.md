---
name: riptide-desktop-automation
description: Guide for running Riptide native macOS and desktop automation (ENVIRONMENT_DESKTOP via --driver macos or --driver cua), configuring riptide-macos-driver v0.3.0+ (LaunchServices Aqua agent, TCC diagnostics, AX-first input, SCStream --video capture), and executing Gherkin desktop suites.
license: Apache-2.0
metadata:
  author: ghchinoy
  version: "1.1.0"
---

# Riptide Desktop Automation (`--driver macos` & `--driver cua`)

Riptide automates native macOS applications alongside Chrome via `genai.EnvironmentDesktop` and MCP desktop drivers (`--driver macos` via [`riptide-macos-driver`](https://github.com/ghchinoy/riptide-macos-driver) v0.3.0+, or `--driver cua` via `cua-driver`).

## Quickstart (`--driver macos` v0.3.0+)

```bash
brew install --cask ghchinoy/tap/riptide-macos-driver
riptide-macos-driver setup     # opens Privacy & Security panes and polls until READY
riptide-macos-driver doctor    # verifies Accessibility, Post Event, Screen Recording, AX probe
```

- **LaunchServices Aqua Agent (`v0.2.0+`):** When spawned inside terminals or servers behind `/usr/bin/login` (e.g., Rex, tmux, SSH), `riptide-macos-driver` automatically launches `/Applications/RiptideMacOSDriver.app` via `open -g -n` and bridges MCP stdio over a `0600` Unix socket (`/tmp/riptide-macos-<uid>/agent.sock`). Pass `--direct` to inspect or run raw in the caller's TCC context.

## Running Desktop Sessions & Gherkin Suites

- **Single ad-hoc run with native `SCStream` MP4 + GIF:**
  ```bash
  riptide run \
    --driver macos \
    --target-app com.apple.calculator \
    --video --gif \
    --prompt "Clear Calculator and calculate 19 * 23"
  ```
- **Multi-app Gherkin behavioral suite (`riptide test`):**
  ```bash
  riptide test suites/macos-desktop/suite.json --dry-run
  riptide test suites/macos-desktop/suite.json --tags "@calculator" --gif
  riptide test suites/macos-desktop/suite.json --gif
  ```
  For `EnvironmentDesktop` runs, Layer 1 Chrome/CDP JS invariants are automatically skipped while Layer 2 trace assertions, Layer 3 structured `Then` verdicts (`verification.json`), `session.mp4`, and `session.gif` are produced normally.

## AX-First Non-Focus-Stealing Input & Native Video (`v0.3.0+`)

- **`click` / `ax_press`:** Targets discrete controls (`AXButton`, `AXCheckBox`, `AXSwitch`, `AXRadioButton`, `AXTab`, `AXPopUpButton`) via direct `AXPress` without stealing window focus; falls back to window activation + `CGEvent` for canvas/custom controls (or when `ax_first: false`).
- **`type` / `ax_set_value`:** Writes `AXValue` directly to settable text controls (`AXTextField`, `AXTextArea`, `AXSearchField`) by coordinate, focused element, or `identifier`/`label`/`title`.
- **`--video` (`start_recording` / `stop_recording`):** Streams logical window frames through `ScreenCaptureKit` (`SCStream`) + `AVAssetWriter` directly into H.264 `sessions/<id>/session.mp4` (`faststart`), with automatic `PNGFrameRecorder` + `ffmpeg` fallback for drivers without native recording.

## Progressive Disclosure References

- Setup, TCC 3-gate troubleshooting & Aqua agent details: [references/macos-driver-setup.md](references/macos-driver-setup.md)
- Gherkin desktop manifest schema, toolkit tips & `act_window` / recording reference: [references/gherkin-and-ax-actions.md](references/gherkin-and-ax-actions.md)

## Inspecting Recorded Runs

- Use `riptide_sessions_list` and `riptide_session_get` over MCP to audit turn counts, action traces, `verification.json`, `session.gif`, and `session.mp4`.
- Launch `riptide viewer --sessions-dir ./sessions` for interactive timeline and video playback.
