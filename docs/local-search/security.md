# Local file search — security model

The companion can list and open files, so the question that matters is: who
can make it do that? This page states what it defends against, how, and what
it does not.

## What an attacker might be

| Attacker | Can they search or open your files? |
|---|---|
| A web page you visit | No |
| A web page using DNS rebinding to look "local" | No |
| Another browser extension | Not without the pairing code from the setup page |
| Another program running as you | Yes — it can read the companion's files, and yours, anyway |
| Another user account on the same computer | Not without your pairing code; see [limits](#limits) |
| Someone on your network | No — the companion listens on `127.0.0.1` only |

## Defences

**Loopback only, with a Host check.** The server binds `127.0.0.1` and refuses
any request whose `Host` header is not `127.0.0.1:<port>` or
`localhost:<port>`. That check is what defeats DNS rebinding: a page that
re-points its own hostname at your machine still sends its own hostname.

**No CORS.** No `Access-Control-*` headers are sent, so a web page cannot read
a response or send the JSON and `Authorization` headers the API needs.

**Pairing needs three things at once.**

1. A browser-extension origin (`chrome-extension://…` or `moz-extension://…`).
   Web origins and callers with no origin are refused.
2. An open pairing window, which only the setup page can open.
3. The six-digit code shown on that page. It works once, for five minutes,
   and five wrong guesses close the window.

The setup page itself shows nothing — no code, no list of browsers, no
controls — unless it is opened with a key that the companion generates at each
start and keeps in your config directory (mode `0600`). The companion opens
the page with that key; running the program again reopens it. A web page,
another extension or another user fetching `/setup` gets a page that says to
start the companion again.

**One token per browser.** Each paired browser gets its own 256-bit token,
valid only with that browser's origin, compared in constant time, and stored
in `pairing.json` (mode `0600`, directory `0700`). The setup page lists paired
browsers and removes them individually.

**The extension checks the companion too.** Before sending its token, the
extension sends a random nonce and requires `HMAC-SHA256(token, nonce)` back.
A program that has taken the companion's port cannot answer, so it never
receives the token. The extension also scans all candidate ports for the
companion that can answer before settling for one that cannot.

**Opening files is narrow.**

- Only a path the companion returned from a recent search can be opened.
- Relative paths and network paths (`\\server\share`) are refused before the
  filesystem is touched.
- Files that would run code when opened — `.exe`, `.bat`, `.lnk`, `.app`,
  `.command`, `.desktop`, `.sh`, extension-less executables, and similar — are
  shown in the file manager instead.
- On Windows the path goes to the shell's file handler directly, never through
  `cmd.exe`, so `&`, `|` and `%` in a file name are just characters.

**Queries are data, not commands.** Index tools are run with argument lists,
not through a shell. The one script involved (PowerShell for Windows Search)
receives the query as numeric character codes, so no quoting trick — including
the typographic quotes PowerShell also accepts — can turn text into script.
Everything's operators and switches are stripped from terms before they reach
`es`.

**Updates are verified and never automatic.** The companion contacts GitHub
only when you click an update button on the setup page or run `--update`. A
download replaces the program only if its SHA-256 matches the release's
`SHA256SUMS` and, on macOS, a signed build carries the project's signing team.

**A paired browser can change one setting**: which available index answers
searches (`POST /v1/config`). Nothing else is configurable over the API.

**Bounded work.** Request bodies are capped at 64 KiB, queries at 1 KiB, pages
at 200 results, alternatives at 16 per query, and a search at 10 seconds. The
regex engine is RE2 (linear time). The server has read and idle timeouts.

**The setup page** has no scripts, cannot be framed, is not cached, and its
actions require the key.

## What the extension stores

In the browser's local extension storage: your search preferences, the
pairing token, the last port, and up to 30 recently opened paths (used to rank
those files higher). Queries and file names go only to `127.0.0.1`. Separately,
while the Local Search settings screen is open with a connected companion, the
extension asks GitHub's public API (at most once a day) for the newest
companion version, to show an update note.

## What the companion stores

In its config directory (`~/.config/fast-travel-companion`,
`~/Library/Application Support/fast-travel-companion` or
`%AppData%\fast-travel-companion`):

| File | Contents |
|---|---|
| `pairing.json` | Paired browsers and their tokens |
| `runtime.json` | Port, setup key and process id while running |
| `companion.json` | Optional settings (port, preferred index) |
| `companion.log` | Start/stop messages and warnings; no queries, paths or tokens |

`fast-travel-companion --uninstall` deletes the directory and the login
startup entry.

## Limits

- **Same-user programs are trusted.** Anything running as you can read
  `pairing.json` and `runtime.json`. It could equally read your files directly.
- **The setup key passes through places other local software can sometimes
  see**: the command line of the browser launch, and browser history. An
  extension with permission to read your tabs or history *and* to contact
  `127.0.0.1` could find it and pair itself. Extensions with those permissions
  can already read every page you visit.
- **`/v1/ping` is unauthenticated.** Anything local can learn that the
  companion is running, its version, and which indexes exist. It does not
  reveal whether other browsers are paired.
- **Search results are file names and paths.** A paired browser extension can
  enumerate them. Pair only the Fast Travel extension.
- **Binaries are not notarized (macOS) or Authenticode-signed (Windows).** The
  installers and the built-in updater verify a SHA-256 checksum, and on macOS
  the signing team. The checksum file comes from the same release, so this
  protects against a corrupted or swapped download, not against someone who
  can publish releases to the repository. See the
  [companion guide](companion.md).

## Reporting a problem

Open an issue on the repository, or contact the maintainer privately for
anything exploitable.
