# Waylight

Waylight is a Wayland greeter for greetd, written in Go with [Weld](https://github.com/metalgrid/weld). It includes a desktop theme browser.

![Waylight sign-in preview with sample accounts in Prism Dark](docs/screenshots/preview.png)

## Install on Arch Linux

Download the x86-64 package and `SHA256SUMS` from the [latest release](https://github.com/metalgrid/waylight/releases/latest) into an empty directory. Run this command there:

```sh
sha256sum -c SHA256SUMS && sudo pacman -U ./waylight-*-x86_64.pkg.tar.zst
```

The package is unsigned. The checksum verifies file integrity, not the publisher’s identity. Installation does not change greetd or PAM settings.

## Preview

```sh
waylight              # Interactive preview with sample accounts
waylight --light      # Start the preview in light mode
waylight --browser    # Open Waylight Themes
```

Preview simulates authentication and power actions. Use sample credentials only.

## Configure greetd

Check that you can log in from a recovery console. Back up `/etc/greetd/config.toml`. Update its `[default_session]` section as shown in the [example](examples/greetd.toml):

```toml
[default_session]
command = "/usr/bin/cage -s -- /usr/bin/env SDL_VIDEO_DRIVER=wayland /usr/bin/waylight --real --state-dir /var/lib/waylight"
user = "greeter"
```

**Only `--real` enables login.** It requires an absolute `GREETD_SOCK` path from greetd. The optional `--state-dir` stores the last username and session after a successful handoff. The greeter account must own this directory with mode `0700`.

- **Sessions:** Waylight reads trusted desktop entries from `/usr/local/share/wayland-sessions/` and `/usr/share/wayland-sessions/`.
- **Accounts:** Install `accountsservice` for account tiles and portraits. Select **Other user** to enter a username manually.
- **Sign-in:** Select an account, then choose **Sign in** for a password or **Face sign-in** for face recognition. Only enrolled users see the face option. It requires an authorized zdr greeter agent and `pam_zdr` in the greetd PAM stack.

**Upgrades:** `waylight` replaces `waylight-greeter` and `waylight-weld`. Update the greetd command before restarting. See the [migration notes](CHANGELOG.md#migration-required).

## Themes

Open **Waylight Themes** from the desktop menu or run `waylight --browser`.

![The Online tab in Waylight Themes showing Aurora and its northern lights wallpaper](docs/screenshots/browser.png)

- **Installed** previews themes without changing the login screen.
- **Online** lets you browse and install themes from the [public catalog](https://github.com/metalgrid/waylight-themes).
- **Configuration** lists the bundled themes (Prism, Tide, and Ember) alongside themes installed from the catalog. **Apply to system** sets the theme and palette for the next greeter launch.

Installation and activation require separate administrator approvals.

The system setting is `/etc/waylight/weld.json`. For personal previews, use `$XDG_CONFIG_HOME/waylight/weld.json` (default `~/.config/waylight/weld.json`).

```json
{"theme": "tide", "palette": "dark"}
```

The greeter searches `/usr/local/share/waylight/themes/`, `/usr/share/waylight/themes/`, then `/var/lib/waylight-themes/`. System themes must be root-owned and not writable by group or others. Preview also supports personal themes in `~/.local/share/waylight/themes/` by default.

To create a theme, copy [Prism](theme/) and edit `base.css`, `light.css`, and `dark.css`. Add an optional `wallpaper.png` or `wallpaper.jpg`. Test with `waylight --preview --theme-dir /absolute/path/to/theme`. If the theme fails validation, Waylight uses embedded Prism.

## Build and test

The standalone build targets Linux x86-64 and requires Go 1.27.5 or later. Runtime dependencies include SDL 3.4, SDL3_ttf, SDL3_image, and Wayland.

```sh
go build -mod=readonly -o target/waylight .
./target/waylight --preview
```

To build the full Arch package from source, run `(cd packaging && makepkg)`.

Run tests from the repository root:

```sh
go test -race ./...
go vet ./...
python3 tests/cage_test.py
```

The D-Bus tests use `dbus-daemon`. The [headless test](tests/cage_test.py) needs Python 3, Cage, a C compiler, pkg-config, Wayland and xkbcommon development files, and a Weston session entry.

[Changelog](CHANGELOG.md) · [GPL-3.0-only](LICENSE) · Copyright 2026–2027 Iskren Hadzhinedev
