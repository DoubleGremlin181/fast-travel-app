# Fast Travel Companion — install, run, remove, release

The companion is one small program with no window. It serves file searches to
the Fast Travel browser extension on the same computer. On Windows, and on
Linux desktops with a system tray, it shows a tray icon with **Open setup
page…** and **Stop**; everywhere, its setup page is the place to pair, update,
stop or remove it.

## Install or update

**macOS / Linux** — in Terminal:

```sh
curl -fsSL https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.sh | bash
```

**Windows** — in PowerShell:

```powershell
irm https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.ps1 | iex
```

Both scripts find the newest `companion-v*` release, download the file for
your system, verify it against the release's `SHA256SUMS` (and, on macOS, its
signing team), stop a running copy, replace it and start it.

| | Installs to |
|---|---|
| macOS, Linux | `~/.local/bin/fast-travel-companion` |
| Windows | `%LOCALAPPDATA%\Programs\FastTravelCompanion\fast-travel-companion.exe` |

**Debian / Ubuntu** — download the `.deb` for your architecture from the
companion release and install it:

```sh
sudo apt install ./fast-travel-companion_<version>_amd64.deb
```

Then start **Fast Travel Companion** from the applications menu. The package
puts the program in `/usr/bin`, starts it at login for whoever logs in (as that
user, never as root), and is updated and removed with `apt`.

## Updating

The companion never checks for updates by itself. Three ways to update:

- **Setup page** — run the companion again (or use the tray icon), click
  **Check for updates**, then **Install version X**. It downloads the release
  from GitHub, verifies it against the release's `SHA256SUMS` (and the signing
  team on macOS), replaces its own file and restarts. Connected browsers stay
  connected.
- **Command line** — `fast-travel-companion --update` does the same.
- **Install script** — running the one-line installer again.

The extension's Local Search settings show a note when a newer companion has
been published (it asks GitHub at most once a day, and only while that screen
is open with a connected companion).

A copy installed from the `.deb` cannot replace itself; update it with `apt`.

**By hand:** download the file from the
[companion releases](https://github.com/DoubleGremlin181/fast-travel-app/releases?q=Companion&expanded=true)
and run it.

- macOS: a browser download is quarantined and not executable —
  `xattr -d com.apple.quarantine <file>; chmod +x <file>`.
- Windows: SmartScreen warns about an unknown publisher — **More info → Run
  anyway**.
- Linux: `chmod +x <file>`.

## First run and pairing

Started by you, the companion opens its setup page in your default browser.
The page shows a six-digit code. In the extension, open **Settings → Local
Search**, type the code and click **Pair**. Pairing also switches local search
on.

To pair another browser, or the same one after reinstalling the extension, run
the companion again: it is already running, so this just reopens the setup
page with a fresh code.

## What it does on your machine

- Listens on `127.0.0.1:7333` (or the next free port up to 7343).
- Registers itself to start when you log in, pointing at wherever the program
  file is. If you move the file, run it once from its new place.

  | OS | Startup entry |
  |---|---|
  | Windows | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` → `FastTravelCompanion` |
  | macOS | `~/Library/LaunchAgents/sh.kavi.fasttravel.companion.plist` |
  | Linux | `~/.config/autostart/fast-travel-companion.desktop` |

- Keeps its settings, pairings and a small log in its config directory
  (see [security](security.md#what-the-companion-stores)).
- Goes online only when you click **Check for updates** / **Install** or run
  `--update`; searching never does.

## Commands

| Command | Effect |
|---|---|
| `fast-travel-companion` | Start, or — if already running — reopen the setup page |
| `--background` | Start without opening the setup page (what login startup uses) |
| `--no-autostart` | Start without registering for login startup |
| `--no-tray` | Start without the tray icon |
| `--update` | Download, verify and install the newest version, then restart |
| `--stop` | Stop the running companion (it starts again at next login) |
| `--uninstall` | Stop it, remove the login startup entry, delete settings and pairings |
| `--version` | Print the version |

The setup page offers the same stop and remove actions under **Stop or
remove**, and lists connected browsers with a **Remove** button each.

After `--uninstall`, delete the program file to finish.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Extension says "Companion not installed or not running" | It is not running: run it. On Linux it needs a graphical login for autostart. |
| "That code doesn't match" | The code is from an earlier page load, or two companions are running. `--stop`, then start once. |
| No results at all (Linux) | No index: install `plocate` and run `sudo updatedb`. |
| New files missing (Linux, plocate) | `updatedb` has not run since; it is usually daily. |
| Files in Documents/Desktop missing (macOS) | Folder access was declined: System Settings → Privacy & Security → Files and Folders. |
| A drive or folder missing (Windows Search) | Not in *Indexing Options*. Install Everything for whole-disk search. |
| Setup page did not open | No default browser handler; run the program from a terminal — it prints the address. |
| No tray icon (Linux) | The desktop has no tray (stock GNOME needs the AppIndicator extension). Run the program again to open the setup page instead. |
| "Update failed … installed by a system package" | It was installed from the `.deb`; update with `apt`. |

The log is `companion.log` in the config directory.

## Building from source

```sh
cd companion
go test ./...
scripts/build.sh            # all targets → companion/dist/
scripts/build.sh 1.2.3      # with a version string
```

| Output | Target |
|---|---|
| `fast-travel-companion-linux-amd64`, `-linux-arm64` | Linux |
| `fast-travel-companion-windows-amd64.exe` | Windows, built without a console window |
| `fast-travel-companion-macos-universal` | macOS, Intel + Apple Silicon in one file |

`scripts/build-deb.sh <version> <amd64|arm64>` wraps a built Linux binary into
`fast-travel-companion_<version>_<arch>.deb`.

The macOS file is assembled from the two architecture builds by
`scripts/makefat` (a small replacement for `lipo`), so no Mac is needed to
build it.

## Releasing

The companion versions independently of the extension and Android app.

- **Actions → Companion Release → Run workflow**, enter a version such as
  `1.0.0`; or
- push a tag: `git tag companion-v1.0.0 && git push origin companion-v1.0.0`.

The workflow (`.github/workflows/companion-release.yml`):

1. **Build and test** on Linux: `go vet`, `go test`, all four binaries and the
   two `.deb` packages.
2. **Sign the macOS binary** on a macOS runner (see below) and run it once.
3. **Publish** a GitHub Release `Companion v<version>` with the four binaries,
   the two `.deb` packages and `SHA256SUMS`. It is published with `make_latest: false`, because the
   app's release must stay "latest": the README's Chrome download link and the
   extension's update check both read `/releases/latest`.

### macOS signing

This follows the approach used for the DockDoor fork: sign with a developer
certificate, do not notarize (that needs Apple's paid Developer Program), and
install through a script so the file is never quarantined.

| Repository secret | Value |
|---|---|
| `SIGNING_CERT_P12` | The signing certificate and private key, exported as `.p12`, base64-encoded |
| `SIGNING_CERT_PASSWORD` | The `.p12` export password |

`companion/scripts/sign-macos.sh` imports the certificate into a throwaway
keychain (with Apple's WWDR G3 intermediate), signs with the hardened runtime
and the identifier `sh.kavi.fasttravel.companion`, verifies the result, and
fails if:

- the designated requirement is hash-based — macOS would then forget the
  folder-access permission on every update; or
- the signing team differs from `TEAM_ID` in `companion/install.sh`, which the
  installer checks downloads against.

Without the secrets the step prints a warning and ships the ad-hoc signature
the Go linker applies. That still runs (the installer clears quarantine), but
macOS will ask for folder access again after each update.

To sign locally, set `SIGNING_IDENTITY` to an identity in your login keychain
and run the script on the built binary.

### What is not packaged

There is no Windows installer (`.msi`/setup) and no macOS `.pkg` or Homebrew
cask. A macOS installer package needs a paid "Developer ID Installer"
certificate to pass Gatekeeper, and neither could be built or tried from the
Linux environment this was developed in. The one-line installers cover both
systems.

### Windows

The executable is not Authenticode-signed. The PowerShell installer avoids the
SmartScreen prompt because files it downloads carry no "from the internet"
mark; a manual browser download will prompt once.

## Compatibility between extension and companion

`/v1/ping` reports `protocolVersion`. The extension accepts a fixed range
(currently exactly `1`) and otherwise shows "companion too old" or "extension
too old" with what to update. Additive protocol changes keep the version;
breaking changes raise it.
