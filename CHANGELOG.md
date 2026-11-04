# Changelog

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
