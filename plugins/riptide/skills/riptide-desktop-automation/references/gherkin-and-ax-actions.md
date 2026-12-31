# Gherkin Desktop Suites, Toolkit Notes & Action Reference

## Gherkin Suite Manifest (`suite.json`) for Desktop Apps

`pkg/suite` and `riptide test` support `driver`, `driver_cmd`, `target_app`, and `video` at both manifest and per-scenario levels (scenario values override manifest defaults; CLI flags override both):

```json
{
  "name": "macos-desktop-showcase",
  "driver": "macos",
  "video": true,
  "use_axt": true,
  "scenarios": [
    {
      "id": "calculator_arithmetic",
      "feature": "desktop-showcase.feature",
      "tags": "@calculator",
      "target_app": "com.apple.calculator",
      "max_turns": 10,
      "assertions": {
        "expected_outcomes": ["goal_achieved"]
      }
    }
  ]
}
```

See the runnable multi-toolkit showcase in `suites/macos-desktop/` (`Calculator`, `Elvish`, `Watcher`).

## macOS Toolkit Grounding Tips

- **AppKit / System Apps (e.g., `com.apple.calculator`):** Expose rich `AXButton` (`identifier`, `label`) and `AXStaticText` (`Last Expression`, `Edit field`) nodes supporting direct `ax_press`.
- **SwiftUI Apps (e.g., `com.mithlond.Mithlond.Elvish`):** Window launch adds a ~350ms settle so initial layout finishes before Turn 1 captures `AXUIElement` nodes. Standard SwiftUI controls (`Button`, `Toggle`, `Slider`, `TextEditor`) expose direct `ax_press` and coordinate-targeted `ax_set_value`.
- **Flutter Desktop & `WKWebView` / Wails Apps (e.g., `wtf.ghc.watcher`, `com.mithlond.eldamo`):** `AXTreeExtractor` sets `AXEnhancedUserInterface` and `AXManualAccessibility` with a 120ms first-activation settle so Flutter Semantics and `AXWebArea` trees populate on Turn 1.

## Companion MCP Tool Surface (`riptide-macos-driver` v0.3.0)

| Tool | Read-Only | Purpose |
|---|:---:|---|
| `permissions_status` | Yes | Check Accessibility, Post Event, and Screen Recording grants (optional `prompt: true`). |
| `doctor` | Yes | Responsible-app attribution, code signature check, 3 TCC gates, window count, live AX probe. |
| `list_windows` | Yes | List on-screen normal-layer windows with `window_id`, `pid`, `app`, `bundle_id`, `title`, and bounds. |
| `observe_window` | Yes | Capture 1:1 logical PNG `ImageContent`, `capture_id` (`mac-cap-N`), and optional BFS `ax_tree`. |
| `act_window` | No | Execute `ENVIRONMENT_DESKTOP` (`click`, `double_click`, `triple_click`, `right_click`, `drag_and_drop`, `type`, `press_key`, `hotkey`, `scroll`, `wait`) or explicit `ax_press` / `ax_set_value`. |
| `start_recording` | No | Start `ScreenCaptureKit` `SCStream` + `AVAssetWriter` H.264 MP4 recording (`output_path`, `fps`). |
| `stop_recording` | No | Finalize active `session.mp4` recording and return `{frames, dropped, width, height}`. |
