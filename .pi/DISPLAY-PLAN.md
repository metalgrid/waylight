# Development Plan: Display scaling and login presentation

> Status: LOCKED
> User approved the requirements and corrections on 2026-10-10.
> Branch: feat/automatic-display-scaling
> Base: c7fb809

## Goal
Implement native automatic output scaling under Cage. Restore the last login identity without authentication. Remove real-mode decorations and increase picture padding.

## Boundaries
- No deployment, service restart, real authentication, power action, or host display changes.
- Preview never connects to output management or writes preferences.
- Keep one spanning greeter window. Separate complete login panels per monitor are outside this change.
- Qt owns rendering scale. Do not multiply QML geometry by output scale.
- Preserve existing authentication cleanup and session-state compatibility.

## Step 1: Native display management
Owner: worker. Dependencies: none. Integrate directly on the feature branch before step 2.

Use official wayland-client and wayland-protocols-wlr crates. Verify current APIs and licenses before adding dependencies.
Use an independent socket connection, never Qt's connection or an inherited WAYLAND_SOCKET stream.
Separate pure policy, configuration loading, protocol snapshots, and worker lifecycle.

Read optional display.json through the existing user/system search order. Honor system-config isolation.
Use bounded regular-file reads, at most 64 KiB. First readable file wins; invalid configuration falls back safely.
Defaults: enabled in real mode, reference 110 PPI, scale 1–3, increment 0.01, fallback 1.
Plausible PPI defaults to 50–500. Physical dimensions default to 50–3000 mm per axis.
Make density, scale bounds, increment, fallback, physical bounds, and PPI bounds configurable and validate them.
Overrides match an exact make/model/serial tuple before connector-only rules. Reject malformed selectors.
Override precedes automatic calculation. Invalid metadata preserves valid nondefault current scale, otherwise fallback.
Use current mode with preferred mode only for estimation. Never change the display mode to obtain metadata.
Quantize requests to Wayland fixed-point. Compare canonical wire values, not exact decimal floats.

Publish snapshots only on manager done. Track live object identities and invalidate finished objects immediately.
Include every head exactly once in configurations; preserve disabled outputs and unrelated settings.
Test and apply use different objects with identical proposals. Retest when pending changes invalidate the tested snapshot.
Serials are opaque, not ordered numbers. Allow only one transaction at a time.
Read back effective state. Suppress repeated failed or rounded proposals until relevant external state changes.
Do not swallow genuine hotplug or mode changes during settlement.

Preserve coordinates by default, including negative coordinates and mirrors.
Reflow only unambiguous contiguous rows or columns when necessary. Preserve ordering and the original anchor.
Reject ambiguous proposals that introduce overlap between previously disjoint outputs.
Account for transformed logical dimensions and checked coordinate arithmetic.

Startup has one 1500 ms budget before Qt initialization. Debounce hotplug for 150 ms.
Later transactions have a 1500 ms budget. Shutdown waits at most 250 ms.
On unsupported protocol, transport loss, or unresolved timeout, continue login without output management.
Never send a late apply after startup expiry. Do not restore display settings at shutdown.
Log bounded decisions, requested/effective scale, source, dimensions, PPI, and errors. Avoid full serial-number disclosure.

Tests: pure policy and layout; private fake Wayland server for dispatch, transactions, failures, deadlines, and hotplug.
Explicitly isolate executable tests from host Wayland environment before exercising real mode.
Verify Cage support through a private headless instance only.

## Step 2: Identity and presentation
Owner: worker. Dependencies: step 1 complete. Integrate directly on the same feature branch.

Extend protected state helpers with a separate username file. Keep existing session file compatibility.
Preserve ownership, permissions, no-follow operations, bounded reads, and atomic replacement.
Save the attempted username only after acknowledged StartSession, independently of session preference saving.
Restore through a presentation-only backend path. Never call choose_user or send Begin during restoration.
Use the validated cached identity even when account discovery omits it. Otherwise retain manual entry.
Apply restoration once before interaction; protect manual edits, selections, keyboard focus, and late discovery.
Update injected backends and test fixtures.

Request Qt.Window plus Qt.FramelessWindowHint only in real mode. Keep preview decorated.
Increase tile padding to 12, tile defaults to 92×116, panel maximum to 608, and retain avatar size 56.
Fit six tiles within the actual available viewport at 640×580. Check RTL and two-line names.
Update theme examples, documentation, configuration fallback values, and tests together.

Tests: protected store, controller acknowledgement boundaries, backend restoration, QML behavior and geometry, executable flows.

## Step 3: Review and verification
Owner: lead and architect. Dependencies: steps 1 and 2.
Review full changes and run sh tests/check.sh plus native display tests.
Require an independent review and fix material findings before delivery.
Keep focused commits with directly coupled tests. Do not push.
Record verified behavior separately from physical-monitor checks that require later user testing.
