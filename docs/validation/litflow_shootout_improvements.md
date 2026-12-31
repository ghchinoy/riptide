# Empirical Validation: Harness Precision & Layer-3 Multi-Keyframe Improvements (`riptide-b3q`)

**Date:** 2026-12-30  
**Issues:** `riptide-b3q`, `riptide-qqw.24`, `riptide-qqw.25`, `riptide-qqw.26`, `riptide-qqw.27`  
**Model:** `gemini-helium` (`ThinkingLevel: LOW`, `max_turns: 12`, `--invariants --verify`)  
**Target:** Local LitFlow Vite dev server (`http://localhost:5173`) executing the exact 3 multi-phase Gherkin scenarios from the `litflow-av7` shootout (`auto-layout`, `designer/resizer`, `schema-node`).

---

## Executive Summary

Following the `riptide-b3q` LitFlow shootout review, we ran an apples-to-apples **BEFORE** (`b119b94`) vs. **AFTER** benchmark against the same 3 multi-phase Gherkin scenarios after landing three surgical harness improvements:

1. **Native `<select>` focus-steal fix + `select_option` skill (`riptide-qqw.25`):** Added `SELECT` (and `A`) to `handleMouseClick`'s direct-hit guard in `pkg/computer/tools_standard.go` (fixing the 100px proximity snap that was stealing focus to adjacent `<input>` checkboxes), and added a Shadow-DOM-piercing `select_option` custom skill (`pkg/computer/tools_select.go`).
2. **`drag_and_drop` coordinate schema + interpolated moves (`riptide-qqw.26`):** Added `start_x`/`start_y`/`end_x`/`end_y` (alongside legacy `x`/`y`/`destination_x`/`destination_y` and pair forms) plus 8 interpolated `mouseMoved` (`Buttons: 1`) steps in `pkg/computer/tools_standard.go`.
3. **Bounded Layer-3 multi-keyframe evidence + Layer-1 invariant handoff (`riptide-qqw.27`):** Captured up to 4 labeled chronological keyframe screenshots/AXTs (`baseline` → intermediate mutations → `final`) in `pkg/computer/computer.go` and passed them together with Layer 1 CDP `InvariantReport` telemetry into `VerifyThenStepsWithContext` (`pkg/computer/verify.go`).

**Overall suite delta:**
- **Suite Verdict:** `FAIL (2/3 passed, 1 failed, 1 unverifiable)` → **`PASS (3/3 passed, 7/7 Then steps PASS, 0 failed, 0 unverifiable)`**
- **Total Turns:** `23` → **`15`** (**-34.8%**)
- **Total Wall Time:** `171.0s` → **`112.0s`** (**-34.5%**)
- **Total Model Latency:** `89.5s` → **`59.8s`** (**-33.2%**)
- **Total Tokens:** `251,077` → **`152,583`** (**-39.2%**)

---

## Before vs. After Per-Scenario Comparison

| Scenario | Metric | Before (`b119b94`) | After (`qqw.25–27`) | Delta |
|---|---|---|---|---|
| **`auto-layout`** *(multi-phase `<select>` reflow + console check)* | Verdict | PASS *(Step 2 `unverifiable`)* | **PASS (2/2 `pass`)** | Eliminated `unverifiable` |
| | Turns | 10 | **5** | **-50.0%** |
| | Wall / Model Time | 64.0s / 38.1s | **33.0s / 19.1s** | **-48.4% / -50.0%** |
| | Total Tokens | 115,658 | **51,065** | **-55.8%** |
| | Root Behavior | Click on `SELECT` snapped `PROXIMITY(88px)->INPUT`; 6 recovery turns | `select_option("Organic (D3-Force)")` in **1 turn**; Layer-3 compared Keyframe 1 vs 2–3 + Layer-1 CDP invariants | 6 turns → 1 turn |
| **`designer/resizer`** *(pre-click hidden check + Shadow DOM resize drag)* | Verdict | **FAIL** *(Step 1 false negative)* | **PASS (3/3 `pass`)** | Eliminated false negative |
| | Turns | 8 | **5** | **-37.5%** |
| | Wall / Model Time | 74.0s / 31.4s | **41.0s / 18.8s** | **-44.6% / -40.2%** |
| | Total Tokens | 86,058 | **50,725** | **-41.1%** |
| | Root Behavior | Turn 4 `drag_and_drop` failed (`no coordinates found`); fell back to 3 turns (`mouse_down`→`move`→`mouse_up`); Step 1 lacked Turn-2 pre-click frame | Turn 4 `drag_and_drop(start_x=438,start_y=592,end_x=498,end_y=652)` succeeded in **1 turn**; Layer-3 verified Keyframe 1 (hidden) → Keyframe 2 (selected) → Keyframe 3 (resized) | 4 turns → 1 turn; FAIL → PASS |
| **`schema-node`** *(control scenario: button click + 3s async chiclets)* | Verdict | PASS (2/2 `pass`) | **PASS (2/2 `pass`)** | Held steady |
| | Turns | 5 | **5** | 0% |
| | Wall / Model Time | 33.0s / 19.9s | **38.0s / 21.9s** | +5.0s / +2.0s *(multi-keyframe verification)* |
| | Total Tokens | 49,361 | **50,793** | +2.9% *(negligible overhead)* |
| **Suite Totals (3 scenarios)** | Verdict | **FAIL (2/3)** | **PASS (3/3 · 7/7 steps)** | **100% precision** |
| | Turns | 23 | **15** | **-34.8%** |
| | Wall / Model Time | 171.0s / 89.5s | **112.0s / 59.8s** | **-34.5% / -33.2%** |
| | Total Tokens | 251,077 | **152,583** | **-39.2%** |

---

## Key Observations

1. **Multi-keyframe verification pays for itself:** Adding up to 4 labeled keyframes (`baseline` + intermediate mutations + `final`) added only **~1.4k tokens** on the control scenario (`schema-node`) while eliminating both the false-negative pre-condition failure on `designer/resizer` and the visual-delta `unverifiable` verdict on `auto-layout`.
2. **Layer 1 → Layer 3 handoff closes runtime-assertion gaps:** Passing Layer 1's `InvariantReport` summary into Layer 3 allowed `VerifyThenStepsWithContext` to empirically pass *"and no console errors"* based on CDP runtime monitoring rather than marking it `unverifiable`.
3. **Deterministic browser skills amplify Computer Use without chasing Playwright:** Fixing `<select>` focus-stealing + adding `select_option` and fixing `drag_and_drop` kept Gherkin specs at 21 selector-free lines while cutting turns by 35–50% on interaction-heavy scenarios.
