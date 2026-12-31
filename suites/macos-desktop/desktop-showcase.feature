Feature: Native macOS Desktop Automation via riptide-macos-driver

  As a macOS QA engineer using Riptide with riptide-macos-driver (ENVIRONMENT_DESKTOP),
  I want to verify real native desktop applications across AppKit, SwiftUI, and Flutter
  using Gherkin behavioral contracts graded by trace assertions and structured Then verdicts.

  @calculator @smoke
  Scenario: Compute arithmetic in macOS Calculator
    Given macOS Calculator is open and visible
    When I clear any prior expression in Calculator
    And I calculate 18 * 14 by interacting with Calculator
    Then the expression history shows "18 × 14"
    And the Calculator display shows "252"

  @elvish @swiftui @local-app
  Scenario: Load a random phrase in Pronouncing Elvish SwiftUI app
    Given Pronouncing Elvish is open and focused
    When I click the "Random" button once
    Then the Elvish phrase text area contains a non-empty Elvish phrase
    And the "PRONOUNCE & SPEAK" control is visible on screen

  @watcher @flutter @local-app
  Scenario: Open Settings modal in Watcher Flutter desktop app
    Given the Watcher desktop application is visible
    When I click the "Settings" button in the left sidebar
    Then the Settings view appears with a "Done" button
    And the Settings view displays "User Identity" and "Custom bd Path" fields
