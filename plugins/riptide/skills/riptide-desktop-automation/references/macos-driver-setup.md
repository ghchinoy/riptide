# macOS Driver Setup, TCC Permissions & Aqua Agent Guide

`riptide-macos-driver` requires three separate macOS Transparency, Consent, and Control (TCC) checks:

1. **Accessibility (`AXIsProcessTrusted`)** — read `AXUIElement` trees, raise windows (`AXRaise`), and dispatch `ax_press` / `ax_set_value`.
2. **CGEvent Post Event (`CGPreflightPostEventAccess`)** — synthesize hardware pointer/keyboard events (`CGEventPost`).
3. **Screen Recording (`CGPreflightScreenCaptureAccess`)** — capture logical window PNGs (`SCScreenshotManager`) and MP4 video (`SCStream`).

## Why `Rex Server`, `tmux`, and SSH Need LaunchServices Aqua Agent Mode

Child CLI processes spawned beneath background terminal servers (such as `Rex Server` launching shells via `uid=0 /usr/bin/login -flp ...`) sit behind a `root` session boundary. Even when `AXIsProcessTrusted()` returns `true` for the parent app, macOS WindowServer often denies `CGPreflightPostEventAccess()` (`false`) and `AXUIElementCopyAttributeValue` with **`AXError.apiDisabled (-25211)`**.

Starting in `v0.2.0`, `riptide-macos-driver` detects incomplete local trust (`PermissionsChecker.hasLocalExecutionTrust()`) and automatically:

1. Launches the signed `/Applications/RiptideMacOSDriver.app` bundle via LaunchServices (`open -g -n ... --args agent --socket /tmp/riptide-macos-<uid>/agent.sock`), running cleanly inside the user's Aqua GUI login session with Developer ID TCC identity `com.ghchinoy.riptide-macos-driver`.
2. Bridges `mcp`, `doctor`, `setup`, and `permissions` transparently over the `0600` per-user Unix domain socket.

## Diagnostic & Lifecycle Commands

```bash
# Inspect effective TCC + AX probe status (uses Aqua agent automatically if needed)
riptide-macos-driver doctor [--json]

# Bypass Aqua agent and inspect/run directly in the calling shell's TCC context
riptide-macos-driver doctor --direct

# Configure /Applications/RiptideMacOSDriver.app even from an already-trusted terminal (e.g. Ghostty)
riptide-macos-driver setup --app

# Manage the background LaunchServices agent
riptide-macos-driver agent status [--json]
riptide-macos-driver agent stop
```

## Pre-Flight Fail-Fast Gate in Riptide

Before Turn 1 of any `--driver macos` session, `pkg/computer.NewMCPDriver` calls `permissions_status` and aborts immediately if `ready` is `false`, preventing wasted Vertex AI calls when Accessibility, Post Event, or Screen Recording grants are missing.
