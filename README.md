# Installer

The musica.studio installer: one Go program that draws its own window (Ebitengine) and installs a product's plug-in formats on Windows, macOS and Linux, keeps a copy of itself to uninstall and update with, and lists the product in Settings > Apps on Windows. Its product today is [FSVR](https://github.com/musicastudio/FSVR), whose CI builds the installers from this repository on every push.

`product/installer.xml` is the whole product: its name and version, the steps the window walks through, each format's files and where they go per OS, and the update feed. `payload/payload.zip` carries the files and is packed at build time from a folder in the layout of FSVR's `bin/`.

A plug-in folder another installer left owned by root (a macOS `.pkg`, or something run with `sudo` on Linux) is given back to the user before the install: the setup asks for an administrator once, through macOS's own prompt or `pkexec`, and changes the owner of that folder alone, not of what is in it. On Windows the setup already runs as an administrator, and a folder that still refuses it is taken for the Administrators group the same way.

## Building

Needs Go (the version in `go.mod`). Windows and macOS cross-compile from any host; Linux needs cgo and the X11 and GL headers, so it builds on Linux, or in Docker from anywhere else.

```bash
./build.sh
```

Beside a local FSVR build (`../FSVR/bin`) that makes `dist/FSVR-Windows-Installer.exe`. `BIN_MACOS` and `BIN_LINUX` name folders for the other two, and `VERSION` overrides the product version; `build.sh` says the rest. `go test .` runs an install and uninstall under a temporary root, checks that the updater refuses a download whose hash does not match, and gets sound packs from a server that fails in every way it can.

`-root <folder>` installs under that folder instead of the real locations and registers nothing, for trying a build without touching the machine.

## Updates

The updater never asks GitHub. It reads `https://musica.studio/updates/<product>/latest.json`, `{"version": "0.5.0", "sha256": {"<setup>": "<hash>"}}`, downloads the setup for its OS from `<version>/<setup>` beside it, and refuses it unless its SHA-256 is the one the manifest names. The server fills that folder from the product's GitHub releases, checking each file against the digest GitHub records, so a release reaches users only once musica.studio has taken it, and a review step can sit in between.

## Sound packs

Before it copies anything, the setup asks `https://musica.studio/packs/v1/` which sound packs this version of the product should have on this OS, and downloads the ones that are missing or differ. The requests and answers are those of `spec/download.md` in [synp](https://github.com/WouterVanNifterick/synp). `<packs>` in `installer.xml` names the server and the folder the packs go in: the install folder on Windows, which every user can read and only an administrator can change, and a folder in the user's home elsewhere.

A pack is downloaded beside its place and only put there once its size and SHA-256 are right, so a download that fails leaves the pack that was there. A failed one is tried three times. `packs.json` in that folder lists what the setup put there, which is all it ever replaces or removes.

- **New install:** without the packs it goes on. If the product needs them (`required="true"`) the last step says they are missing and offers to try again.
- **Silent update:** if the new version needs packs that are not there and cannot be had, it changes nothing and waits for the next login.
- **At each login:** the updater also gets packs that are missing or newer, without a new release of the product.

## Logs

Every install, from the window or silent, adds to `install.log` beside the install state (`<Program Files>/musica.studio/<product>` on Windows, the user's config folder elsewhere), and the updater writes `update.log` there.

## Font

The window draws in Analog Whispers, a licensed font that stays out of this repository. `build.sh` cuts it to ASCII and scrambles it into `payload/font.bin` when `Analog Whispers.ttf` is present; without it the installer draws in Go Mono.

## AI use disclosure

Installer was built using [Claude Code](https://claude.com/claude-code) with Claude Opus 5.5.

## Licence

GPLv3 ([LICENSE](LICENSE)). `product/LICENSE` is the product's own licence, shown on the licence step.
