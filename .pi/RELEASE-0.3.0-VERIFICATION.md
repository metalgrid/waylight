# v0.3.0 release verification

## Scope

The release includes the display and login commits after v0.2.0, plus face authentication and default account selection.
Master advances without a history rewrite.

## Checks

- `sh tests/check.sh` passes after the version update.
- Rust tests: 85 passed.
- QML tests: 82 passed.
- Rust formatting, Clippy, and QML lint pass.
- Isolated executable tests pass, including eleven headless Cage scenarios.
- `cargo build --locked --release` passes for version 0.3.0.
- `bash -n packaging/PKGBUILD` passes.
- The package function succeeds in a temporary staging directory.
- Staged binaries, display documentation, display example, and changelog exist and contain data.

## Review

The release check covers face consent, controller cleanup, enrollment visibility, default selection, and display identity validation.
The D-Bus methods and signal payloads agree with the local zdr source.
The separate review agent could not run because its provider quota expired.
The release owner completed the check directly.

## Limits

This run does not test a physical camera, live PAM authentication, or physical monitor changes.
Face sign-in needs a compatible zdr daemon and a configured greetd PAM stack.
Scan feedback remains English. The face agent does not reconnect after setup or connection failure.
No installed packages, live authentication settings, or system services changed.
