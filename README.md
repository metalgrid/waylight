# Waylight

Waylight is a Wayland login greeter and theme browser for Linux. It uses Go and [Weld](https://github.com/metalgrid/weld).
It speaks greetd IPC, displays PAM prompts and uses logind for power controls.
The desktop browser can preview themes offline or fetch them from the [public catalog](https://github.com/metalgrid/waylight-themes).

![Waylight sign-in preview with sample accounts in Prism Dark](docs/screenshots/preview.png)

Copyright 2026–2027 Iskren Hadzhinedev. [GPL-3.0-only](LICENSE) · [Changelog](CHANGELOG.md) · [Migration](#migration-from-earlier-builds)

## Build and preview

Use Go 1.27.5 or later on Linux x86-64. The build downloads the pinned modules in [go.mod](go.mod).
Install SDL 3.4, SDL3_ttf, SDL3_image and a working Wayland graphics stack.

```sh
go build -mod=readonly -trimpath -ldflags="-s -w" -o target/waylight .
./target/waylight --preview
./target/waylight --browser
```

**Preview is the default**, even if `GREETD_SOCK` exists. Use sample text only.
Select **Preview: Success** to change the simulated result. The sample password does not determine the result.
Preview uses demo identities and sessions. It ignores greetd and does not request real power actions.
Use `--light` at startup or switch palettes in the upper left.

## Arch Linux package

Download the package and `SHA256SUMS` from the [release page](https://github.com/metalgrid/waylight/releases).
Run `sha256sum -c SHA256SUMS` in the download directory before installation.
To build the package from a full source checkout, run `makepkg` in [packaging/](packaging/).
The package includes the greeter, theme browser, Go theme service, polkit actions, and three themes.
It does not change the active display manager, greetd command, or PAM configuration.

## Migration from earlier builds

**The package and executable are now named `waylight`. There are no compatibility links.**
Version 0.4.0 replaces the Rust/Qt implementation and the development build named `waylight-weld`.
The last Rust/Qt release is [v0.3.0](https://github.com/metalgrid/waylight/tree/v0.3.0).

1. Confirm that you have a working recovery console. Test login changes in a disposable VM first.
2. Keep the previous package and a backup of the working greetd configuration.
3. Preview the new build before switching. The new interface uses English only.
   It does not import Qt theme, language or monitor JSON settings. The compositor controls monitor configuration.
4. Configure the new greeter command using [examples/greetd.toml](examples/greetd.toml).
   Use `/usr/bin/waylight --real` after the Cage options. Do not copy the command into a running desktop session.
5. Check that the greeter account owns `/var/lib/waylight` with mode 0700 if you use `--state-dir`.
   The Arch package includes a tmpfiles rule for this directory.
6. Verify cancellation, failed authentication, a successful login, logout, and a second login.
   If a check fails, restore the previous package and configuration from the recovery console.

## Waylight Themes

Open **Waylight Themes** from the desktop application menu, or run `waylight --browser`.
The standalone build supports local previews without installation.
Use the package for system integration. The desktop entry never starts a real login.

![The Online tab in Waylight Themes showing Aurora and its northern lights wallpaper](docs/screenshots/browser.png)

1. **Installed** lists local and packaged themes. Select a theme to see its colors and wallpaper.
   Choose Light or Dark. Select **Launch preview** to open the interactive greeter with sample accounts.
2. **Online** contacts the [public catalog](https://github.com/metalgrid/waylight-themes).
   Select a theme to fetch its screenshot. Select **Install theme** to request administrator approval.
   After approval, the desktop process downloads and verifies the theme files. Installation does not activate the theme.
3. **Configuration** lists trusted system themes only. Choose a theme and palette.
   Select **Apply to system** to request separate administrator approval. The next greeter startup reads the selection.

The greeter never contacts the catalog. Local previews work offline.
The browser checks file hashes against the HTTPS catalog. These hashes detect mismatches, not publisher identity.
The privileged Go service (`org.waylight.Theme1`) uses the system bus and polkit.
The service accepts only validated theme names and files. It cannot download files or write to caller-selected destinations.
Installation uses a short-lived, single-use authorization for one bus connection and theme name.
The service will not overwrite existing themes. It writes the selection atomically to `/etc/waylight/weld.json`.
Both operations require a desktop polkit agent. Neither changes greetd or PAM.

### CSS themes

The package ships **Prism**, **Tide** (teal), and **Ember** (amber). Each theme has light and dark palettes.

Set the default in `/etc/waylight/weld.json` for real login. Use `~/.config/waylight/weld.json` for a personal preview:

```json
{"theme": "tide", "palette": "dark"}
```

Use a lowercase theme directory name of 1–64 letters, digits, hyphens or underscores. Start with a letter or digit.
The optional palette is `dark` (default) or `light`. The greeter reads the file at startup.
The palette switch does not save changes. Only the administrator sets the persistent login theme.

- Real login ignores XDG variables. It reads only `/etc/waylight/weld.json`.
  It searches `/usr/local/share/waylight/themes/`, `/usr/share/waylight/themes/`, then `/var/lib/waylight-themes/`.
- Preview reads `waylight/weld.json` under `$XDG_CONFIG_HOME` (default `~/.config`), then `$XDG_CONFIG_DIRS` (default `/etc/xdg`), then `/etc`.
  It searches `waylight/themes/` under `$XDG_DATA_HOME` (default `~/.local/share`), then `$XDG_DATA_DIRS` (default `/usr/local/share:/usr/share`).
- Preview also searches the download directory last. The service uses a separate root-owned systemd state directory, not the private greeter state directory.
- The first matching directory supplies all theme files. Without a config, Waylight looks for `prism`.
  A missing theme or a failed validation restores the [embedded Prism theme](theme/).
- For temporary testing, `--theme-dir /absolute/path` bypasses config and theme lookup. `--light` overrides the starting palette.

To create a personal theme from the repository root:

```sh
theme_dir="${XDG_DATA_HOME:-$HOME/.local/share}/waylight/themes/custom"
mkdir -p "$theme_dir"
cp theme/*.css "$theme_dir/"
```

Set `"theme": "custom"` in the preview config. Start `./target/waylight` without any flags.

Edit `dark.css` or `light.css` to change the palette. Edit `base.css` for shared rules.
For example, append this rule to `dark.css` for a solid red sign-in button:

```css
primary { gradient: none; background-color: #cf3020; }
```

Restart the preview to read changes. The theme button switches between the two loaded palettes.
Weld CSS supports selectors such as `tile:selected`, `primary:hover`, `avatar::part(face)`, `password`, and `dropdown`.
The panel sets the default text color. The wallpaper sets the clock color.
To replace the mountain background, add one `wallpaper.png` or `wallpaper.jpg` beside the CSS.
The greeter centers the image and crops it to fill the screen without stretching it.
Use at most 16 MiB, 8192 pixels per side, and 16,777,216 pixels total.
A theme without a wallpaper uses the mountain artwork. Invalid artwork triggers the Prism fallback.
Go controls the layout, caption sizes, and login behavior. Check both palettes and all prompts before deployment.

Supply all three regular CSS files, each at most 1 MiB. Keep the JSON configuration within 4 KiB.
Do not use symlinks for the files. In real mode, root must own the files and all parent directories.
Do not give groups or other users write access. Give the greeter read access.
The same ownership rules apply to the real login configuration. Waylight logs read, trust, and CSS validation errors.

## Real mode and limits

Only `--real` enables the login backend. It requires an absolute `GREETD_SOCK` from greetd.
Never set that variable manually to test a running host greeter.
The optional `--state-dir` needs an existing private absolute directory. The greeter saves preferences only after an acknowledged handoff.
In real mode, exit 0 means greetd acknowledged session startup. A missing reply does not authorize a retry.

Choose a trusted Wayland session before selecting a user. A saved username or the first available account starts selected, without submitting.
Preview starts with Alex selected. Choose **Other user** for manual entry. Use Enter to submit or Escape to cancel.
The greeter handles secret, visible, information and error prompts. A user switch waits for cleanup.
Selecting an account starts normal sign-in immediately. Enrolled users can choose **Face sign-in** before starting or at the first masked prompt.
At that prompt, Waylight discards any typed password and cancels the current conversation.
It waits for greetd to confirm cleanup before requesting a fresh sign-in for the same account and session.
The button grants one-time consent only. It does not appear in preview or after you submit a secret.
Face sign-in requires an authorized zdr greeter agent and a working `pam_zdr` integration for greetd.
PAM controls verification and fallback. The Go app never opens the camera.
Real power buttons require an affirmative logind capability. Restart and shutdown require confirmation.

Account discovery can add up to three seconds at startup. The greeter uses manual entry if AccountsService is unavailable.
The isolated tests do not establish screen-reader support, physical face recognition, or real PAM and desktop handoff.

## Verification

From the repository root, run:

```sh
go test -race -count=1 ./...
go vet ./...
python3 tests/cage_test.py
```

The executable test requires Python 3, Cage, a C compiler, pkg-config, Wayland client and xkbcommon development files, and a trusted Weston desktop entry.
It uses a private headless compositor, a virtual keyboard, synthetic data and fake greetd. It inspects the session request without executing it.
The desktop service tests use private D-Bus daemons.
