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
│   │   ├── pairing/    # bearer-token security, pairing window
│   │   ├── protocol/   # wire types (PingResponse, SearchRequest, …)
│   │   ├── query/      # query parser (simple, glob, regex modes)
│   │   └── server/     # loopback HTTP server + per-OS file opener
│   └── scripts/
│       ├── build.sh    # cross-compile to companion/dist/ (linux-amd64, linux-arm64, windows-amd64, macos-universal)
│       └── makefat/    # joins the darwin amd64+arm64 builds into one universal binary (lipo replacement)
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
cd android && ./gradlew assembleDebug   # Debug APK
cd android && ./gradlew bundleRelease   # Release AAB (requires signing env vars)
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
cd android && ./gradlew connectedAndroidTest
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
   Google Play, and attaches all artifacts (including `chrome-extension.zip`,
   which is Chrome's only distribution channel — see issue #36) to a GitHub Release

Do NOT manually edit version numbers in source files.

### Companion releases

The companion daemon versions **independently** of the extension/Android app and is **not** included in the main Release workflow. It is built and published by `.github/workflows/companion-release.yml` via two triggers:

- **Manual:** Actions → Companion Release → Run workflow → enter a version (e.g. `1.0.0`).
- **Tag push:** push a `companion-v*` tag (e.g. `git tag companion-v1.0.0 && git push --tags`); the workflow derives the version from the tag.

Both paths cross-compile all targets on a single `ubuntu-latest` runner (`linux-amd64`, `linux-arm64`, `windows-amd64.exe`, `macos-universal`), generate a `SHA256SUMS` file, and publish a GitHub Release with all five files attached. The macOS binary is ad-hoc signed by the Go linker but not notarized, so the install guide has users clear the quarantine flag. Uses only `GITHUB_TOKEN` — no additional secrets required.

Distribution is **GitHub Releases only** (no store submission). AppImage packaging is a future enhancement.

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

The four `CHROME_*` secrets (client id/secret, refresh token, extension id) were
retired in July 2026: the Chrome Web Store rejected the extension under the
Single Purpose policy (issue #36), so the Chrome build is distributed via the
`chrome-extension.zip` asset on each GitHub Release instead.

## Key Architecture Decisions

- **Native Android over web wrapper:** The app uses device-specific APIs (installed app detection, home screen widget, WorkManager for background refresh) that aren't available in a WebView wrapper.
- **Config URL model:** Users point the app/extension at a hosted JSON file. This lets config be shared across devices and updated without a new app release.
- **Shared test fixtures:** `shared/test-fixtures/` contains JSON fixtures used by both the extension (Vitest) and Android (JUnit5) to ensure behavioral parity.
- **Firefox manifest merging:** `manifest.firefox.json` is deep-merged over `manifest.json` at build time by `extension/scripts/build.mjs`, not maintained as a separate full manifest.
