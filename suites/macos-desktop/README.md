# macOS Desktop Gherkin Showcase (`--driver macos`)

Runnable example pairing **Riptide Gherkin BDD verification**, **native macOS desktop automation (`riptide-macos-driver`)**, and **hardware-accelerated `SCStream` MP4 video recording**.

## Scenarios (`desktop-showcase.feature`)

| Scenario ID | Tags | Toolkit | Target App Bundle ID | Video |
|---|---|---|---|---|
| `calculator_arithmetic` | `@calculator @smoke` | AppKit / System | `com.apple.calculator` | `session.mp4` |
| `elvish_random_phrase` | `@elvish @swiftui @local-app` | SwiftUI | `com.mithlond.Mithlond.Elvish` | `session.mp4` |
| `watcher_settings_modal` | `@watcher @flutter @local-app` | Flutter Desktop | `wtf.ghc.watcher` | `session.mp4` |

## Prerequisites

```bash
brew install --cask ghchinoy/tap/riptide-macos-driver
riptide-macos-driver setup
riptide-macos-driver doctor   # Expect Status: READY
```

> **Note:** On macOS terminals that spawn shells under `/usr/bin/login` (e.g., Rex), `riptide-macos-driver` v0.2+ automatically launches and bridges to `/Applications/RiptideMacOSDriver.app` via LaunchServices.

## Running

```bash
# 1. Preview expanded matrix offline (no GCP credentials or GUI launched)
riptide test suites/macos-desktop/suite.json --dry-run

# 2. Run built-in Calculator smoke scenario with native SCStream MP4 + GIF
riptide test suites/macos-desktop/suite.json --tags "@calculator" --gif

# 3. Run full 3-toolkit Gherkin suite (requires Elvish.app and Watcher.app installed)
riptide test suites/macos-desktop/suite.json --gif

# 4. Run a single scenario directly via `riptide run --feature`
riptide run \
  --driver macos \
  --target-app com.apple.calculator \
  --feature suites/macos-desktop/desktop-showcase.feature \
  --tags "@calculator" \
  --video --gif
```

Each executed scenario writes `sessions/<session_id>/session.mp4`, `session.gif`, `verification.json` (Layer 3 structured `Then` verdicts), and `session.log`, inspectable interactively in `riptide viewer`.
