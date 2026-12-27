# Local file search — platforms and feature comparison

Every platform answers the same queries with the same rules; what differs is
the index underneath, and therefore what can be found and how completely.

## At a glance

| | Windows | macOS | Linux | Android |
|---|---|---|---|---|
| How it runs | Companion + extension | Companion + extension | Companion + extension | Built into the app |
| Default index | Everything if its `es` tool is installed, else Windows Search | Spotlight | KDE Baloo, else GNOME Tracker, else plocate | MediaStore |
| Needs setup | Install companion, pair | Install companion, pair | Install companion, pair; plocate if no desktop index | Allow media access; or all files access in the GitHub build |
| What is covered | Windows Search: indexed locations (user folders by default). Everything: all local drives | Everything Spotlight indexes (not excluded folders, not most system files) | Baloo/Tracker: your home. plocate: the whole filesystem as of the last `updatedb` (usually daily) | Shared storage: photos, videos and audio; everything with all files access (GitHub build only) |
| Documents (PDF, Office) | Yes | Yes | Yes | GitHub build with all files access — see [Android](#android) |
| Folders as results | Yes | Yes | Yes | GitHub build with all files access |
| Searches as you type | Yes | Yes | Yes | Yes |
| Tray icon | Yes | No (setup page only) | Yes, where the desktop has a tray | n/a |
| Choose the index in settings | Yes | Only one index | Yes | Only one index |

## Query features

| Feature | Windows Search | Everything | Spotlight | Baloo | Tracker | plocate | MediaStore |
|---|---|---|---|---|---|---|---|
| Words, `OR`, `-exclude`, `"phrase"` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Wildcards `*` `?` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Regex | ✅ ¹ | ✅ native ² | ✅ ¹ | — ³ | — ³ | ✅ ¹ | ✅ ⁴ |
| Match in the folder path | file name only ⁵ | ✅ | ✅ via folder pass ⁶ | index-dependent | file name only ⁵ | ✅ | ✅ |
| All words used to narrow the index | longest word | ✅ | longest word | longest word | longest word | ✅ | longest word |
| Search file contents | ✅ ⁷ | — | ✅ | ✅ ⁷ | — | — | — |
| Folder filter pushed to the index | — | — | ✅ (`-onlyin`) | — | — | ✅ | — |
| Type and date filters | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Sort by relevance / modified | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| Home folder searched first | index is user folders | ✅ | index is user content | index is home | index is home | ✅ | n/a |

1. The index has no regex. Literal text is extracted from the pattern to fetch
   candidates, which the companion then filters with the real regex (RE2).
   Always marked `degraded`. A pattern with no literal text at all
   (`^\d+$`) returns nothing on Windows Search and scans a capped slice on
   plocate and Spotlight.
2. Everything runs the regex itself, in its own dialect. Common syntax behaves
   the same; RE2-only syntax such as `(?i)` or `\p{L}` may match nothing there.
3. If plocate is also installed, regex queries are routed to it. Otherwise
   regex returns nothing.
4. Android uses Java's regex engine, which accepts lookaround and
   backreferences that the companion (RE2) rejects.
5. A word that appears only in a folder name does not find the files inside.
   `path:` terms are never used to query a name-only index.
6. Spotlight cannot be queried by path. The companion finds folders whose name
   matches (up to 10) and lists what is inside them (up to 100 each), so
   `s tax` finds `Tax 2024/receipt.pdf`.
7. Only the longest word of a multi-word query is checked against contents.

"Longest word" in the narrowing row matters with the caps below: for
`commonword zebra`, an index that is asked only for `commonword` can fill its
cap before reaching the one file that also contains `zebra`. Everything and
plocate are asked for both words at once.

## Candidate caps

The index is asked for candidates, each candidate is checked on disk, and only
then are results ranked. The cap bounds that work per query.

| Backend | Cap per query branch | When the cap is hit |
|---|---|---|
| Windows Search | 500 rows, newest first | Older matches are left out |
| Everything | 2000 under your profile, then 2000 on all drives | Later matches in Everything's order are left out |
| Spotlight | 500 by name, plus up to 10 folders × 100 files, plus 500 by contents | Further matches in Spotlight's order are left out |
| Baloo / Tracker | 500 | Further matches are left out |
| plocate | 2000 under your home, then 500 on the whole disk | Later paths in database order are left out |
| MediaStore | 1000 rows, newest first | Older matches are left out |

Hitting a cap sets `degraded: true`; the results view then shows a `+` after
the count. Adding a word, a type filter or a folder narrows the search below
the cap.

### Why 500 is not always enough

On an index limited to your own files (Windows Search, Spotlight, Baloo) 500
candidates for one word is plenty. On a whole-disk index it is not: Everything
and plocate also hold every file under `C:\Windows`, `Program Files`,
`/usr`, `node_modules` and so on, in an order that has nothing to do with
relevance. A common word such as `report` or `config` can match thousands of
those before any of your documents. That is why those two backends search your
home folder first with a larger cap, are asked for every word of the query at
once, and why results in hidden and dependency folders are ranked down.

## Windows

- **Windows Search** is queried through PowerShell and ADO (`SystemIndex`).
  It only knows the locations enabled under *Indexing Options*; by default
  that is your user folders. Each search starts a PowerShell process, so
  expect a few hundred milliseconds per query.
- **Everything** (voidtools) is used automatically when its command-line tool
  `es.exe` is on `PATH`. It is far faster and covers all local drives, but
  indexes names only — no file contents.
- Opening a file uses the shell's file association. `.exe`, `.bat`, `.lnk`
  and similar are shown in Explorer instead of being run.
- The companion is built without a console window and starts from the
  `HKCU\…\Run` key.

## macOS

- **Spotlight** is queried through `mdfind` on `kMDItemFSName` (names), and on
  `kMDItemTextContent` when contents are requested.
- Spotlight only returns files the companion is allowed to read. The first
  search touching Desktop, Documents or Downloads makes macOS ask for access;
  if you decline, those files are missing from results (System Settings →
  Privacy & Security → Files and Folders).
- File names are compared in NFC, so `résumé` typed in the browser matches a
  name stored decomposed.
- The binary is universal (Intel and Apple Silicon), signed with a developer
  certificate and not notarized — see the [companion guide](companion.md#macos-signing).
- Starts from a LaunchAgent in `~/Library/LaunchAgents`.

## Linux

- **Baloo** (KDE; `baloosearch6` or `baloosearch`) and **Tracker** (GNOME;
  `tracker3`) are used when present. Both match whole words or word prefixes
  rather than arbitrary substrings, so `port` may not find `report.pdf` there.
- **plocate** (or `locate`) is the fallback and the regex backend. It matches
  substrings of the full path, but is only as fresh as the last `updatedb`
  run, and skips whatever `updatedb.conf` prunes (often `/tmp`, network
  mounts).
- If the preferred index returns nothing — Baloo with indexing switched off,
  say — the companion asks the next available one before reporting no results.
- Showing a file "in its folder" opens the folder; it does not select the file.
- Starts from an XDG autostart entry in `~/.config/autostart`.

## Android

- Uses `MediaStore.Files`, the system's own index of shared storage.
- **The app ships as two builds** that differ only here:

  | Build | Where | Local search finds |
  |---|---|---|
  | `play` | Google Play | Photos, videos, audio |
  | `full` | APK on GitHub Releases | The same, or — with **All files access** — documents, downloads, media and folders: everything in shared storage |

  Google Play does not accept the all-files permission
  (`MANAGE_EXTERNAL_STORAGE`) for this purpose, so only the `full` build
  declares it. There you switch it on yourself on a system settings screen
  (Android 11+), or choose media only.
- Media access uses `READ_MEDIA_*` (Android 13+) or `READ_EXTERNAL_STORAGE`.
  On Android 10 and earlier that storage permission already covers every file,
  in both builds.
- The two builds have the same app id. Play re-signs what it distributes, so
  moving between a Play install and the GitHub APK means uninstalling first.
- Other apps' private data (`Android/data`, app-internal storage) is never
  visible, in either build.
- Search runs as you type, after a short pause.
- Files open through a `FileProvider` content URI with the system chooser;
  folders open in the system Files app.
- No companion, pairing or network is involved.

## Choosing the index

The companion picks the first available backend in this order: Baloo, Tracker,
plocate (Linux); Everything, Windows Search (Windows); Spotlight (macOS). It
re-checks what is installed about every half minute, so installing Everything
or plocate later needs no restart.

When more than one is available, the extension's **Settings → Local Search →
Search index** lets you pick one, or return to Automatic. The choice is saved
in the companion's config file, which can also be edited by hand:

```json
{ "preferredIndexer": "plocate" }
```

| OS | Config file |
|---|---|
| Windows | `%AppData%\fast-travel-companion\companion.json` |
| macOS | `~/Library/Application Support/fast-travel-companion/companion.json` |
| Linux | `~/.config/fast-travel-companion/companion.json` |

Ids: `wsearch`, `everything`, `spotlight`, `baloo`, `tracker`, `plocate`. The
same file accepts `"port"` (default 7333).
