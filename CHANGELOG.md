# Changelog

## 0.4.2

Selecting an account no longer starts authentication. Choose **Sign in** or **Face sign-in** before the first PAM prompt.

Waylight no longer cancels a password prompt to start face recognition. That switch could trigger the zdr cooldown and cause PAM to count cancellations as failed logins. Repeated attempts could lock the account.

Selecting the current account again leaves its prompt intact. Explicit cancellation or switching accounts can still count as a failure under local PAM policy. This release does not change PAM or zdr settings.

## 0.4.1

Enrolled users can now choose **Face sign-in** at the first masked prompt, even after selecting an account starts normal sign-in.

Waylight clears any typed password and waits for greetd to confirm cancellation before it starts a new conversation for the same account and session. The action grants one-time consent. It disappears after you submit a secret.

Face sign-in requires an authorized zdr greeter agent and a working `pam_zdr` integration for greetd. This update does not change PAM settings.

Tests covered cancellation, account switching, password fallback and simulated zdr consent. **Physical camera login remains unverified.**

## 0.4.0

Waylight now uses Go and Weld throughout. This release removes the Rust/Qt greeter and configuration utility.

### Changes

- Handle real greetd sessions, PAM prompts, saved account and session preferences, logind power controls and optional zdr consent.
- Preview a login with sample accounts using `waylight --preview`. Preview is the default.
- Open **Waylight Themes** from the desktop or run `waylight --browser`.
- Browse installed themes and the [online catalog](https://github.com/metalgrid/waylight-themes).
- Install new themes and select the system theme with separate polkit approvals.
- Use Prism, Tide or Ember with light and dark palettes. CSS themes can include PNG or JPEG wallpapers.

### Migration required

The package and binary are now **waylight**. There are no aliases for `waylight-greeter` or `waylight-weld`.
Before restarting greetd, update its foreground Cage command to launch **`/usr/bin/waylight --real`**.
Keep a working recovery console and the previous package and configuration.
See the [example configuration](https://github.com/metalgrid/waylight/blob/v0.4.0/examples/greetd.toml) and [migration guide](https://github.com/metalgrid/waylight/blob/v0.4.0/README.md#migration-from-earlier-builds).

The interface is English-only. The compositor controls display configuration.
Legacy Qt theme, language and display settings do not carry over.
The package does not configure PAM, enable services or switch your display manager.

## 0.3.0

### Display and login

- Add automatic per-monitor scaling through native Wayland output management under Cage.
- Add optional `display.json` settings for density, scale limits, and monitor overrides.
- Keep login available when display configuration fails.
- Remember the username after an acknowledged session launch.
- Select the remembered username without starting authentication.
- Select the first discovered account when no remembered username exists.
- Preserve user input and focus when account discovery finishes later.
- Use frameless windows for real sign-in and retain window decorations in preview.
- Improve user tile size and spacing.

### Face authentication

- Add optional zdr integration through the system bus.
- Offer face sign-in for enrolled users when zdr is available.
- Require a face-button action for one-shot consent to the selected user's greetd request.
- Keep PAM responsible for authentication and password fallback.
- Show face scan status without replacing PAM prompts.
- Translate the face-button label into all ten supported non-English languages.

Face sign-in requires a compatible zdr daemon and `pam_zdr` in the greetd PAM stack.
The package does not configure PAM or enable services.
A failed agent setup disables face sign-in until the greeter restarts.
Face scan status text remains English.

### Packaging

- Set Cargo and Arch package versions to 0.3.0.
- Install `DISPLAY.md` and `display.json.example` with the package documentation.

## 0.2.0

- Add theme support, localization, and the polkit-controlled configuration utility.
