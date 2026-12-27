# Fast Travel App — Claude Code Guide

## Repo Layout

```
fast-travel-app/
├── extension/          # Browser extension (TypeScript + esbuild)
│   ├── src/            # Source: background, newtab, options, popup, core, ui
│   ├── tests/
│   │   ├── unit/       # Vitest unit tests
│   │   └── e2e/        # Playwright e2e tests (Chrome)
│   ├── scripts/        # build.mjs — builds Chrome or Firefox dist
│   ├── manifest.json   # Chrome manifest (base)
│   └── manifest.firefox.json  # Firefox overrides (deep-merged over base)
├── android/            # Native Android app (Kotlin + Compose)
│   └── app/src/
│       ├── main/       # Application source
│       ├── test/       # JUnit5 unit tests
│       └── androidTest/# Compose instrumented tests
├── companion/          # Go desktop companion daemon (localhost HTTP, OS indexer backends, pairing)
│   ├── cmd/
│   │   └── fast-travel-companion/ # main entrypoint
│   ├── internal/
│   │   ├── autostart/  # login autostart (XDG .desktop, Windows Run key, macOS LaunchAgent)
│   │   ├── config/     # companion-local JSON config (port, preferred indexer, allowed origins)
│   │   ├── index/      # Indexer backends (Linux Baloo/Tracker/plocate, Windows Search/Everything, macOS Spotlight) + Registry
│   │   ├── pairing/    # per-browser tokens, one-time pairing code, revoke
│   │   ├── proc/       # OS-specific child-process handling (hidden windows on Windows)
│   │   ├── protocol/   # wire types (PingResponse, SearchRequest, …)
│   │   ├── query/      # query parser (simple, glob, regex modes)
│   │   ├── server/     # loopback HTTP API, keyed setup page, per-OS file opener
│   │   ├── tray/       # tray icon (Windows, Linux; stub on macOS, which would need cgo)
│   │   └── update/     # find newest companion release, verify, replace the binary
│   ├── install.sh      # one-line installer for macOS/Linux (checksum + signing-team check)
│   ├── install.ps1     # one-line installer for Windows
│   └── scripts/
│       ├── build.sh    # cross-compile to companion/dist/ (linux-amd64, linux-arm64, windows-amd64, macos-universal)
│       ├── build-deb.sh # wrap a built Linux binary into a .deb
│       ├── makefat/    # joins the darwin amd64+arm64 builds into one universal binary (lipo replacement)
│       └── sign-macos.sh # developer-certificate signing used by the release workflow
├── shared/
│   ├── config/         # default-config.json + config.schema.json
│   └── test-fixtures/  # JSON fixtures shared by extension and Android tests
└── tools/
    ├── validate-config.mjs        # Validates shared/config/default-config.json
    ├── bump-version.mjs           # Called by GitHub Actions release workflow
    ├── test-version-consistency.mjs # Verifies version is in sync across all files
    └── auto-update-domains/       # Weekly domain health checker with pluggable
                                   # sources (Wikipedia, FMHY) that auto-commits
                                   # mirror updates to main
```

## Building

### Extension
```bash
cd extension && npm run build          # Chrome → extension/dist/
cd extension && npm run build:firefox  # Firefox → extension/dist/
```

### Android
```bash
cd android && ./gradlew assembleFullDebug    # Debug APK, "full" flavor (all-files access available)
cd android && ./gradlew assemblePlayDebug    # Debug APK, "play" flavor (what Google Play gets)
cd android && ./gradlew bundlePlayRelease    # Release AAB for Google Play (requires signing env vars)
cd android && ./gradlew assembleFullRelease  # Release APK for GitHub Releases (requires signing env vars)
```

### Companion (Go daemon)
```bash
companion/scripts/build.sh             # Cross-compile → companion/dist/ (linux-amd64, linux-arm64, windows-amd64.exe, macos-universal)
companion/scripts/build.sh 1.2.3       # Pin a specific version string
```

## Running Tests

### Extension unit tests
```bash
cd extension && npm test
```

### Extension e2e tests (needs Chrome installed)
```bash
cd extension && npm run build && npm run test:e2e
```

### Android unit tests
```bash
cd android && ./gradlew test
```

### Android instrumented tests (needs device or emulator)
```bash
cd android && ./gradlew connectedFullDebugAndroidTest
```

### Companion unit tests
```bash
cd companion && go test ./...
```

### Config validation
```bash
node tools/validate-config.mjs
```

### Version consistency check
```bash
node tools/test-version-consistency.mjs
```

## Releasing

Releases are fully automated via GitHub Actions. After merging to `main`:

1. Go to **Actions → Release** in the GitHub UI
2. Click **Run workflow**
3. Select bump type: `patch`, `minor`, or `major`
4. The workflow bumps versions, builds, signs, publishes to Firefox AMO and
   Google Play (the `play` Android flavor), and attaches all artifacts (including `chrome-extension.zip`,
   which is Chrome's only distribution channel — see issue #36) to a GitHub Release

Do NOT manually edit version numbers in source files.

### Companion releases

The companion daemon versions **independently** of the extension/Android app and is **not** included in the main Release workflow. It is built and published by `.github/workflows/companion-release.yml` via two triggers:

- **Manual:** Actions → Companion Release → Run workflow → enter a version (e.g. `1.0.0`).
- **Tag push:** push a `companion-v*` tag (e.g. `git tag companion-v1.0.0 && git push --tags`); the workflow derives the version from the tag.

The workflow has three jobs: **build** (Linux: vet, test, cross-compile `linux-amd64`, `linux-arm64`, `windows-amd64.exe`, `macos-universal`), **sign-macos** (macOS runner: `companion/scripts/sign-macos.sh`), and **publish** (GitHub Release with the four binaries, two `.deb` packages and `SHA256SUMS`).

- The release is published with `make_latest: false`. The app release must stay "latest": the README's Chrome link and the extension's update check read `/releases/latest`.
- macOS signing uses a developer certificate without notarization (same approach as the DockDoor fork). It needs the `SIGNING_CERT_P12` and `SIGNING_CERT_PASSWORD` secrets; without them the binary ships ad-hoc signed and the job warns. The signing team must match `TEAM_ID` in `companion/install.sh`.
- Users install with `companion/install.sh` / `companion/install.ps1`, which are fetched from `main` — changes to them take effect without a release.

Distribution is **GitHub Releases only** (no store submission). Design, platform differences and the security model are documented in `docs/local-search/`.

## CI Secrets (for maintainers)

All secrets live in **GitHub → Settings → Secrets and variables → Actions**.

| Secret | Purpose | Where to rotate |
|---|---|---|
| `ANDROID_KEYSTORE_BASE64` | Android signing keystore (base64) | Re-encode keystore file |
| `ANDROID_KEY_ALIAS` | Keystore key alias | Android keystore |
| `ANDROID_KEY_PASSWORD` | Key password | Android keystore |
| `ANDROID_STORE_PASSWORD` | Store password | Android keystore |
| `FIREFOX_API_KEY` | Firefox AMO API | [addons.mozilla.org/developers](https://addons.mozilla.org/developers/) |
| `FIREFOX_API_SECRET` | Firefox AMO API | addons.mozilla.org |
| `GOOGLE_PLAY_SERVICE_ACCOUNT_JSON` | Play Store publish | [Google Play Console](https://play.google.com/console) |
| `SIGNING_CERT_P12` | macOS companion signing certificate (.p12, base64) — optional | Keychain Access → export |
| `SIGNING_CERT_PASSWORD` | Password of that .p12 — optional | Chosen at export |

The four `CHROME_*` secrets (client id/secret, refresh token, extension id) were
retired in July 2026: the Chrome Web Store rejected the extension under the
Single Purpose policy (issue #36), so the Chrome build is distributed via the
`chrome-extension.zip` asset on each GitHub Release instead.

## Key Architecture Decisions

- **Native Android over web wrapper:** The app uses device-specific APIs (installed app detection, home screen widget, WorkManager for background refresh) that aren't available in a WebView wrapper.
- **Config URL model:** Users point the app/extension at a hosted JSON file. This lets config be shared across devices and updated without a new app release.
- **Shared test fixtures:** `shared/test-fixtures/` contains JSON fixtures used by both the extension (Vitest) and Android (JUnit5) to ensure behavioral parity.
- **Local file search reuses OS indexes:** the companion (desktop) and the Android app never build their own file index; they query the platform's (Windows Search/Everything, Spotlight, Baloo/Tracker/plocate, MediaStore) for a superset of candidates and apply shared matching and ranking on top. Parity between the Go and Kotlin pipelines is held by `shared/companion-protocol/fixtures/`.
- **Companion trust model:** loopback + Host check, extension-only origins, a one-time code from a setup page that only the companion can open, per-browser tokens, and the extension verifying the companion before sending its token. See `docs/local-search/security.md` before changing any of it.
- **Android flavors (`play` / `full`):** the two differ only in local file search's reach. `full` (the APK on GitHub Releases) declares `MANAGE_EXTERNAL_STORAGE` in `android/app/src/full/AndroidManifest.xml`, so search can cover documents, downloads and folders. `play` (the AAB the Release workflow uploads to Google Play) must never declare it — Play does not accept it for this use — and searches media only. Code asks `canRequestAllFiles()` (backed by `BuildConfig.ALL_FILES_ACCESS`) rather than assuming. Guards: `PlayManifestTest`, a merged-manifest check before the Play upload, and the publish plugin being disabled for `full`. Never add the permission to `src/main`.
- **Companion must stay cgo-free:** every target is cross-compiled from Linux with `CGO_ENABLED=0`. That is why the tray icon exists on Windows and Linux only.
- **Firefox manifest merging:** `manifest.firefox.json` is deep-merged over `manifest.json` at build time by `extension/scripts/build.mjs`, not maintained as a separate full manifest.
