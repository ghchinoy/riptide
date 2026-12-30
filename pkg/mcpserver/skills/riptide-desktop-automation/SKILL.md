---
name: riptide-desktop-automation
description: Guide for running Riptide desktop application automation (ENVIRONMENT_DESKTOP via --driver macos or --driver cua), verifying macOS TCC Accessibility and Screen Recording permissions pre-flight, and reviewing session telemetry.
license: Apache-2.0
metadata:
  author: ghchinoy
  version: "1.0.0"
---

# Riptide Desktop Automation & Session Telemetry

Riptide supports desktop UI automation alongside Chrome via `genai.EnvironmentDesktop` and pluggable MCP desktop drivers (`--driver macos` or `--driver cua`).

## Native macOS Driver (`--driver macos`)

1. **Permissions pre-flight:** The native Swift companion (`riptide-macos-driver`) exposes `permissions_status` over MCP stdio. Riptide runs a fail-fast TCC pre-flight check before launching a desktop session to verify both **Accessibility** and **Screen Recording** permissions are granted to the signed `.app` bundle.
2. **Targeting an app:** Pass `--driver macos --target-app "<App Name or Bundle ID>"` to scope screenshots (`ScreenCaptureKit`), `AXUIElement` trees, and `CGEvent` input to the target application window.
3. **Cross-platform / background input:** Use `--driver cua` with `--driver-cmd` when delegating to `cua-driver` on macOS, Linux, or Windows.

## Inspecting Desktop & Browser Sessions

- Use `riptide_sessions_list` and `riptide_session_get` over MCP to audit recorded turn counts, tool invocations, safety alerts, and media artifacts (`session.gif`, `session.mp4`).
- For visual timeline inspection and interactive replay, launch the embedded Session Viewer (`riptide viewer --sessions-dir ./sessions`).
