# Display scaling and login verification

## Scope
Branch: `feat/automatic-display-scaling`, based on `c7fb809`.
Implementation through `1a159d1` satisfies `.pi/DISPLAY-PLAN.md` within the isolated test scope.
The implementation keeps one spanning greeter window. It does not duplicate login panels across monitors.

## Review
An independent architect reviewed the native display implementation and the complete integrated source.
Both reviews found no material issues. The reviewer had read-only tools and did not run tests.
The lead reviewed the integration diffs, ran display tests, and ran the complete verification suite.
`git diff --check c7fb809..HEAD` passed.

## Executed checks
The lead ran `cargo test --locked display::`: all 23 display tests passed.
The lead ran `sh tests/check.sh`: all checks passed.

- Formatting and locked build.
- 81 Rust tests, including 23 display tests.
- All-target Clippy with Rust warnings denied.
- QML lint checks.
- 77 QML checks.
- CLI and preview isolation checks.
- 11 private headless Cage scenarios.

The C++ build reports Qt header warnings about QChar and SFINAE completeness.
These warnings do not fail the build. Rust Clippy reports no denied warnings.

## Verified behavior
Private Wayland fixtures exercise discovery, coherent snapshots, test/apply transactions, cancellation, hotplug, readback, and failure suppression.
They also check independent socket ownership, deadlines, and shutdown.
Pure tests cover configuration validation, scale calculation, overrides, invalid metadata, and conservative layouts.

Private Cage 0.3.1 advertises output-management v4.
The executable test verifies fractional-scale application and readback at 1.0117.
All test children use isolated display connections; preview does not contact the display-management test socket.

Protected-state tests check bounded reads, permissions, links, temporary paths, and atomic replacement.
Executable tests verify username persistence only after acknowledged session start.
They also verify independent preference-save failures and no writes after failed or uncertain launches.
Restoration presents the cached identity without submitting authentication requests.

QML tests cover restoration guards, late account discovery, real-only frameless flags, and enlarged tiles.
Viewport checks cover six tiles at 640×580, two-line names, LTR/RTL, and ordinary/wide scrollbars.
The lead visually inspected the LTR minimum-size viewport screenshot; the row fits without clipping.
The implementation worker also reports visual inspection of the RTL viewport screenshot.

## Evidence
- Final suite: `/tmp/waylight-final-check.log`
- Private Cage: `/tmp/waylight-checks/cage-*.txt`
- Viewport images: `/tmp/waylight-login-ux-checks/viewport-*.png`
- Native scaling configuration: `DISPLAY.md`
- Operator guidance: `README.md`

These temporary evidence files are local and may not survive system cleanup.

## Limits
Physical-monitor EDID accuracy, hotplug, mixed-DPI rendering, and decoration behavior still need hardware testing.
The tests do not establish real PAM, logind, seat ownership, or VT handoff behavior.
DPI-based scaling estimates comfort; it does not recover a desktop user's preferred scale.
Compositors can round requested scales. Unsupported output management leaves the current configuration unchanged.
No packages, services, system configuration, host outputs, or real login sessions changed during this work.
No branch push or deployment occurred.
