# Local file search — how it works

`s <query>` in Fast Travel searches files on the device you are using. It is off
by default.

- [Platforms and feature comparison](platforms.md) — what each OS can and cannot do
- [Security model](security.md) — who may search and open your files, and why
- [Companion guide](companion.md) — installing, updating, stopping, removing, releasing
- [Wire protocol](../../shared/companion-protocol/README.md) — endpoints and query semantics

## The two halves

A browser extension cannot read your disk, and Android cannot run a desktop
daemon, so the feature is built twice around one shared contract.

```
 Desktop                                         Android
 ───────                                         ───────
 New tab page  ──s report──▶ results view        Search screen ──s report──▶ results screen
      │                           ▲                    │                         ▲
      │ HTTP on 127.0.0.1         │ JSON               │ in-process              │
      ▼                           │                    ▼                         │
 Fast Travel Companion (Go) ──────┘              Kotlin search pipeline ─────────┘
      │                                                │
      ▼                                                ▼
 the OS's own file index                         MediaStore
 (Windows Search / Everything,
  Spotlight, Baloo / Tracker / plocate)
```

Neither half builds an index of its own. Each asks the index the operating
system already keeps, then applies the same matching, filtering and ranking
rules to what comes back.

## What happens when you search (desktop)

1. **Intercept.** On the new tab page, `s <query>` is caught before normal
   command parsing — but only if local search is enabled, this browser is
   paired, and your config has no command using `s` (your config always wins).
2. **Verify.** Before its first request the extension asks the companion to
   prove it holds this browser's token. Only then is the token sent.
3. **Parse.** The companion turns the query into a small tree: words are ANDed,
   `OR` or `|` separates alternatives, `-word` excludes, `"a phrase"` keeps
   words together, `path:word` must match the folder path. Wildcard mode adds
   `*` and `?`; regex mode treats the whole query as one RE2 pattern.
4. **Ask the index for candidates.** The tree is reduced to what the OS index
   can answer quickly — usually "paths containing these literal words". This is
   deliberately a *superset*: the index is allowed to return too much, never
   too little. Each backend caps how many candidates it takes (see
   [platforms](platforms.md#candidate-caps)).
5. **Check each candidate.** The companion stats every candidate (dropping
   stale index entries) and runs the full query against its name and path. This
   is what makes results identical across indexes with very different query
   languages.
6. **Filter, rank, sort, paginate.** Type, date and folder filters apply; then
   results are scored:

   | Signal | Points |
   |---|---|
   | Name starts with a query word | 30 |
   | Name contains a query word | 20 |
   | Only the folder path matches | 10 |
   | Under your home folder | +12 |
   | You opened it from results before | +5 |
   | In a hidden or dependency folder (`.cache`, `node_modules`, …) | −15 |
   | More recently modified | up to +1 (tie-breaker) |

   A query that itself starts with a dot (`.bashrc`) lifts the hidden-folder
   penalty.
7. **Show.** The results view lists 50 at a time. If any backend hit its
   candidate cap the response is marked `degraded` and the footer shows a `+`
   ("Showing 50 of 500+ files"): there may be more matches than were examined.
8. **Open.** Enter opens the selected file with its default app; Shift+Enter
   shows it in the file manager. The companion only opens paths it returned
   from a recent search, and shows programs and scripts in their folder instead
   of running them.

## Searching file contents

With **Contents** ticked, backends that index text also look inside files.
Those hits are tagged "in contents" and rank below name matches. Content
results come straight from the OS index: the companion cannot re-check them,
so on Windows Search and Baloo a multi-word query matches files containing the
longest word; Spotlight applies the whole query.

## Android

The Android app runs the same parser, matcher, filters and scoring in Kotlin
(kept in step by the shared fixtures in `shared/companion-protocol/fixtures/`)
over rows from MediaStore, as you type. There is no companion, no pairing and
no network. It finds photos, videos and audio; the build from GitHub Releases
can also be given "All files access" to cover everything in shared storage
(the Google Play build cannot ask for it). See
[platforms](platforms.md#android).

## Where the code lives

| Piece | Location |
|---|---|
| Companion entry point, flags, lifecycle | `companion/cmd/fast-travel-companion/` |
| Index backends, candidate reduction, ranking | `companion/internal/index/` |
| Query parser | `companion/internal/query/` |
| HTTP API, setup page, file opening | `companion/internal/server/` |
| Pairing, tokens | `companion/internal/pairing/` |
| Login startup | `companion/internal/autostart/` |
| Tray icon (Windows, Linux) | `companion/internal/tray/` |
| Update check and install | `companion/internal/update/` |
| Extension client (discovery, verification) | `extension/src/core/companion-client.ts` |
| Results view and toolbar | `extension/src/newtab/local-search-*.ts` |
| Settings screen | `extension/src/options/screens/local-search.ts` |
| Android pipeline and MediaStore source | `android/app/src/main/kotlin/sh/kavi/fasttravel/localsearch/` |
| Protocol schema and shared fixtures | `shared/companion-protocol/` |
