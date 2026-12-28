# Fast Travel App

**Supercharge your search bar.** Turn your search bar into a command line for the web. Define short triggers and jump straight to the sites and searches you use most — available as a browser extension for Chrome and Firefox, and as a native Android app.

> **This is the v2 successor to [fast-travel](https://github.com/DoubleGremlin181/fast-travel).** The original self-hosted static page (v1) remains fully functional and available, and now shares this project's config format, default commands and look.

## What you can do

Instead of bookmarks, history, and half-remembered URLs, type a short command and go straight there:

| Type… | …and go to |
|---|---|
| `g kittens` | a Google search for "kittens" |
| `ddg privacy` | the same search on DuckDuckGo |
| `r/technology` | the r/technology subreddit |
| `$AAPL` | an Apple stock quote |
| `yt lofi beats` | a YouTube search |
| `gh fast-travel` | a GitHub search |
| `w black holes` | a Wikipedia article search |
| `ap balatro` | the app on the right store for your device |
| `mp coffee` | nearby coffee on Google Maps |
| `hn` | Hacker News |

Every command is yours to configure — change the triggers, point them anywhere, or add your own.

## Features

- **Command-based navigation** — short triggers route to any site or search you set up.
- **Inline suggestions** — autocomplete as you type, per command, from the search engines you choose.
- **"I'm feeling lucky"** — Ctrl/Cmd+Enter jumps straight to the first result via the `defaultLuckyUrl` config field (browser extension, and Android with a hardware keyboard).
- **Bring your own config** — keep your commands in a JSON file you host yourself and sync the same setup across every device and browser, or use the built-in defaults and edit them in-app.
- **Device-aware routing** — one command can resolve to the right destination per device (e.g. `ap` opens Steam on desktop, the Play Store on Android).
- **Groups & themes** — organize and personalize your command set, with light/dark modes and multiple styles.
- **Browser extension** — a fast, focused new tab page plus address-bar integration.
- **Android app** — a home-screen widget and the ability to launch installed apps straight from search.
- **Local file search** — `s <query>` finds files on your own device: through an optional companion app on Windows, macOS and Linux, and natively on Android ([details](#local-file-search)).
- **Private by design** — no servers, no accounts, no ads, no tracking. Your settings stay on your device.

## Install

| Platform | Link |
|---|---|
| Firefox | [![Firefox Add-ons](https://img.shields.io/amo/v/fast-travel?label=Firefox%20Add-ons&logo=firefoxbrowser)](https://addons.mozilla.org/firefox/addon/fast-travel/) |
| Android | [![Google Play](https://img.shields.io/badge/Google%20Play-Fast%20Travel-green?logo=googleplay)](https://play.google.com/store/apps/details?id=sh.kavi.fasttravel) |
| Chrome / Chromium | [GitHub Releases](https://github.com/DoubleGremlin181/fast-travel-app/releases/latest) — see below |

### Chrome install (GitHub Releases)

Fast Travel isn't on the Chrome Web Store: its single-purpose policy doesn't allow
one extension to offer both a new tab page and search-engine integration, and
splitting or stripping the extension would defeat the point. Install it from the
[latest release](https://github.com/DoubleGremlin181/fast-travel-app/releases/latest)
instead:

1. Download `chrome-extension.zip` and extract it to a folder you'll keep around
   (Chrome loads the extension from that folder).
2. Open `chrome://extensions`, enable **Developer mode** (top right).
3. Click **Load unpacked** and select the extracted folder.

Heads up: unpacked extensions don't auto-update. Fast Travel shows a notice on the
new tab page when a newer release is available — download the new zip, extract it
over the same folder, and hit the reload icon on `chrome://extensions`.

Fast Travel pins its extension ID, so your commands, history, and settings follow
the extension rather than the folder it was extracted into. Extracting a new
release somewhere else won't lose them.

### Direct download (GitHub Releases)

Every release also ships installable artifacts on the
[Releases page](https://github.com/DoubleGremlin181/fast-travel-app/releases):

- **Android** — download `app-release.apk` and install it (you'll need to allow
  installs from your browser/file manager in Android settings). This is a signed,
  ready-to-run build.
- **Firefox** — `firefox-extension.zip` is **unsigned**; release Firefox only installs
  signed add-ons, so use the Firefox Add-ons listing. (Developer/Nightly builds can
  load it as a temporary add-on.)

## Local file search

Off by default. Once enabled, typing `s <query>` on the new tab page (or in the Android app) shows matching files in a results view with sorting, type/date filters, list and grid layouts, and keyboard navigation.

- **Desktop browsers** — a browser extension cannot read your disk, so search is served by the **Fast Travel Companion**, a small program you run on your computer. It reuses the index your OS already maintains rather than building its own:

  | OS | Index used |
  |---|---|
  | Windows | [Everything](https://www.voidtools.com/) if its `es` command-line tool is installed, otherwise Windows Search |
  | macOS | Spotlight |
  | Linux | KDE Baloo, GNOME Tracker, or `plocate` |

  Install it with one line, then enter the code it shows under the extension's **Settings → Local Search**:

  ```sh
  # macOS / Linux
  curl -fsSL https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.sh | bash
  ```
  ```powershell
  # Windows (PowerShell)
  irm https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.ps1 | iex
  ```

  The companion starts when you log in, listens only on `127.0.0.1`, goes online only when you ask it to update, and answers only browsers you paired with a code. On Windows and most Linux desktops it has a tray icon. Debian/Ubuntu users can install the `.deb` from the companion release instead. It opens files you pick with their default app, and shows programs and scripts in their folder rather than running them. `fast-travel-companion --uninstall` removes it.

- **Android** — built in, no companion. Turn it on under **Settings → Suggestions → Local file search** and allow **All files access** to search documents, downloads, media and folders (or choose media only for just photos, videos and audio).

Local search works on the new tab page, not from the address bar.

More: [how it works](docs/local-search/README.md) · [platform comparison](docs/local-search/platforms.md) · [security model](docs/local-search/security.md) · [companion guide](docs/local-search/companion.md).

## v1 vs v2

| | v1 (`fast-travel`) | v2 (`fast-travel-app`) |
|---|---|---|
| Architecture | Self-hosted static page | Browser extension + Android app |
| Installation | Fork → deploy → set as search engine URL | Install from Firefox Add-ons, Google Play, or GitHub Releases (Chrome) |
| Hosting required | Yes (GitHub Pages or own server) | No |
| Platform support | Any browser with custom search engine support | Chrome, Firefox, Android only |
| Config | Same format: `config.json` in your fork, a config URL, or a copy edited as JSON in the page | Remote URL sync or local in-app editing with a visual editor |
| Search suggestions | In the page, for engines that let a web page read them (Google, YouTube, Wikipedia; others fall back to the default engine's) | All platforms; site-specific suggestions per command, plus the address bar |
| Device integration | None (a web page) | New tab page, address-bar keyword, Android widget, installed-app launching, browser-history suggestions |

Both read the same config format and ship the same default commands (v1 imports them from `shared/` here every week), so one hosted JSON file can drive all of them.

**Choose v1** if you prefer no browser extension, need any-browser support, or want a fully self-hosted solution.  
**Choose v2** if you want a native Android app, one-click install, or address-bar and device integration.

## Quick Start

1. Install the extension or Android app
2. Open Settings → Configuration → set a remote config URL (or use the built-in default)
3. Type a command in your browser's address bar or the Android search widget

## Demo

Type a command, get redirected — straight from the new-tab search bar, with live
suggestions as you go. A few examples: `g mechanical keyboards` (Google),
`r/mechanicalkeyboards` (a subreddit), `yt lofi hip hop radio` (YouTube),
`w machine learning` (Wikipedia), `$TSLA` (a stock quote).

![Browser demo — typing commands and landing on the right page](docs/demo/browser-demo.gif)

### On Android

The same commands run from the Android search bar — and open the matching native app when
it's installed (YouTube, Wikipedia, Maps), falling back to the browser otherwise.

![Android demo — commands opening native apps and the browser](docs/demo/android-demo.gif)

## Development

### Prerequisites
- Node.js 22+
- JDK 17+
- Go 1.23+ (companion only)
- Android SDK (API 36)

### Extension

```bash
cd extension
npm install
npm run build          # Chrome
npm run build:firefox  # Firefox
npm test               # Unit tests
npm run test:e2e       # End-to-end tests (requires Chrome)
```

### Android

```bash
cd android
./gradlew assembleDebug   # Debug APK
./gradlew test            # Unit tests
./gradlew connectedAndroidTest   # Instrumented tests (requires device/emulator)
```

### Companion

```bash
cd companion
go test ./...          # Unit tests
scripts/build.sh       # Cross-compile all targets → companion/dist/
```

### Config validation

```bash
node tools/validate-config.mjs
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT — see [LICENSE](LICENSE).
