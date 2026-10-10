# TODO: Display scaling and login presentation

> Plan: .pi/DISPLAY-PLAN.md
> Branch: feat/automatic-display-scaling

## Progress: 5/5 completed
- [x] Create a clean feature branch and review the approved design.
- [x] Implement native display policy, worker, isolated tests, and documentation.
- [x] Implement protected identity restoration and presentation changes with tests.
- [x] Review all changes and resolve material findings.
- [x] Run complete verification and record hardware limits.

## Ownership
The lead owns the branch and integration. Workers operate sequentially in the primary checkout.
No worker creates or removes worktrees. No deployment or host display changes are permitted.

## Step 1 verification (2026-10-10)
- Official Smithay APIs/protocol sources and MIT licenses checked; independent native connection ignores inherited WAYLAND_SOCKET.
- Pure policy/config/layout and private Wayland fixtures: 23 display tests pass (79 Rust tests total).
- `sh tests/check.sh` passes: fmt, locked build/test, strict all-target Clippy, qmllint, 59 QML tests, isolated executable flows.
- Private headless Cage 0.3.1 advertises output-management v4; test/apply/readback verified at requested/effective 1.0117.
- Verification log: `/tmp/waylight-display-full-check.log`; Cage evidence: `/tmp/waylight-checks/cage-ack.txt`.
- No step 2, authentication semantic changes, deployment, service operations or host output changes. Hardware EDID/mixed-DPI/hotplug checks remain for later user testing.
- Worker left this tracker and the locked plan uncommitted for the lead.

## Step 2 verification (2026-10-10)
- Separate protected `username` state, bounded reject-oversize reads, atomic replacement and independent ACK-only saves. Existing `session` format retained.
- Startup backend delivery and one-shot QML restoration are presentation-only; omitted accounts are allowed. Edits, clicks, session choices, focus and late discovery do not replace user intent. Deliberate tile activation still dispatches once.
- Real-mode window flags are frameless; preview stays decorated. Defaults: tile 92×116, avatar 56, padding 12, panel maximum 608. Actual viewport geometry checked at 640×580 in LTR/RTL, with two-line names and ordinary/wide scrollbars. Short-window gaps keep normal prompts and Cancel visible.
- Requested step 1 integration correction: auth Shutdown is sent, bounded display shutdown runs, then auth worker join retains the existing exit/handoff rules.
- Final `sh tests/check.sh` passes: fmt, locked build/test, strict all-target Clippy, qmllint, 81 Rust tests (including all 23 native display tests), 77 QML checks, CLI/preview isolation and 11 private headless Cage executable cases.
- Executable cases verify ACK-only persistence, failure/lost-ACK nonwrites, independent save failures, omitted-account restoration with no pre-submit authentication, and oversized-cache manual fallback. No real authentication or power action is executed.
- Evidence: `/tmp/waylight-step2-full-check.log`, `/tmp/waylight-checks/cage-*.txt`, `/tmp/waylight-login-ux-checks/viewport-{ltr,rtl,ltr-wide-bar,rtl-wide-bar}.png`. RTL screenshot visually inspected; assertions check all four viewport cases.
- Commits: `dde8201`, `4c44d67`, `67cd53d`, `ef1ea36`, `52fb6be`, `7f86c50`, `34fceb9`, `1a159d1` (new history only; no push).
- Step 3 review and verification are complete. See `.pi/DISPLAY-VERIFICATION.md` for results and hardware limits.
- No deployment, sudo, service changes, host display changes, per-monitor greeter windows, display-settings GUI, worktree operations or history rewriting.

## Final review
- Independent source reviews found no material issues in either implementation step.
- The lead reviewed integration changes and reran all 23 display tests.
- The lead then ran `sh tests/check.sh`; all checks passed.
- The lead inspected the minimum-size LTR screenshot. The six-tile row fits without clipping.
- Final log: `/tmp/waylight-final-check.log`.
- The branch remains local. No push or deployment occurred.
