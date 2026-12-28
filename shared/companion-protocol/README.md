# Fast Travel Companion Protocol

Cross-platform JSON contract between the **fast-travel local-search companion daemon** (Go),
the **browser extension** (TypeScript), and the **Android app** (Kotlin).

All types are defined in [`protocol.schema.json`](./protocol.schema.json).  
Fixtures are in [`fixtures/`](./fixtures/).

## Running the validator

```bash
node shared/companion-protocol/validate.mjs
```

Exit 0 = all fixtures pass; exit 1 = errors.  Use as a CI gate or pre-commit hook.

**Note:** The enum constants inside `validate.mjs` (e.g., `OS_VALUES`, `QUERY_MODES`) mirror those in `protocol.schema.json` and must be kept in sync when the schema's enums change.

---

## Endpoints

All endpoints are HTTP/JSON on `127.0.0.1`. Requests whose `Host` header is not
`127.0.0.1:<port>` or `localhost:<port>` are refused with 403 (this is the
defence against DNS rebinding). Request bodies are limited to 64 KiB.

### Companion port

The daemon listens on `127.0.0.1` at default port **7333**.  If that port is busy, it scans upward through **7333–7343**.  Clients discover the active port and capabilities via `/v1/ping`.

| Method / Path | Auth | Request body | Response body |
|---|---|---|---|
| `GET` or `POST /v1/ping[?c=<nonce>]` | none | — | `PingResponse` |
| `POST /v1/pair` | extension Origin + pairing code | `PairRequest` | `PairResponse` or `ErrorResponse` |
| `POST /v1/search` | Bearer token | `SearchRequest` | `SearchResponse` or `ErrorResponse` |
| `POST /v1/open` | Bearer token | `OpenRequest` | `OpenResponse` or `ErrorResponse` |
| `POST /v1/config` | Bearer token | `{"preferredIndexer": "<id>" \| ""}` | `{"ok": true}` or `ErrorResponse` |

`GET /setup` and `POST /setup/*` serve the companion's own setup page and are
not part of the client contract.

### Pairing

1. The user starts the companion (again). It opens `/setup?k=<key>` — the key
   exists only in the user's config directory — which opens a five-minute
   pairing window and shows a six-digit code.
2. The client sends `POST /v1/pair` with `{clientName, code}`. Its `Origin`
   must be `chrome-extension://…` or `moz-extension://…`.
3. On success the response carries a token for that Origin alone. The window
   closes; a code works once.

Errors: `unauthorized` (not an extension origin), `pairing_closed` (no open
window), `bad_code` (wrong code; five wrong codes close the window) — all 403.

### Authentication

Authenticated endpoints require `Authorization: Bearer <token>` **and** the
`Origin` the token was issued to. Each paired client has its own token.

### Verifying the companion

Before sending its token anywhere, a client should confirm the daemon holds
it: `POST /v1/ping?c=<random nonce>` returns
`proof = hex(HMAC-SHA256(token, nonce))` when the caller's Origin is paired.
(POST, because browsers omit `Origin` on an extension's GET requests.) A daemon
that cannot produce the proof must not be sent the token.

`PingResponse.paired` describes the calling Origin only.

### Search limits

`query` ≤ 1024 bytes; `pageSize` defaults to 50 and is capped at 200; at most
16 `OR` alternatives; 10-second time limit (504). An unknown `queryMode` is
`unsupported_mode`.

### Opening files

`POST /v1/open` accepts only an absolute, non-network path that the companion
returned from a recent search. Files that would execute when opened are
revealed in the file manager instead, as if `reveal` were true.

### Choosing the index

`POST /v1/config` sets which available indexer serves searches; `""` returns
to automatic selection. An id that is not currently available is refused with
`indexer_unavailable`. `PingResponse.preferredIndexer` reports the choice
(absent when automatic); `defaultIndexer` is the one actually in use.

### Protocol version

`PingResponse.protocolVersion` is currently `1`. Additive changes (new optional
fields, new error codes) keep it; breaking changes raise it. Clients state the
range they accept and report a mismatch to the user.

---

## 1. Object types

All named types are in `protocol.schema.json#/$defs`.

| Type | Description |
|------|-------------|
| `PingResponse` | Returned by `GET /v1/ping` — companion identity, OS, indexer list |
| `IndexerInfo` | One indexer entry inside `PingResponse.indexers` |
| `Capabilities` | Feature flags for an indexer (all booleans) |
| `PairRequest` / `PairResponse` | Pairing flow |
| `SearchRequest` | Search query with mode, sort, filters, pagination |
| `Sort` / `Filters` / `DateRange` | Sub-objects of `SearchRequest` |
| `SearchResponse` | Paginated results |
| `FileResult` | A single file match |
| `FileType` | Enum shared by `FileResult.type` and `Filters.types` |
| `OpenRequest` / `OpenResponse` | Open-file action |
| `ErrorResponse` | Error payload for any failed request |
| `AstNode` | Parsed query AST node (oneOf six shapes) |

### `FileResult.id` — canonical choice

`FileResult.id` is the **absolute path** of the file (identical to `FileResult.path`).
Using the path as the id keeps it stable across companion restarts and human-readable in
logs.  Implementations that cannot guarantee a stable absolute path (e.g. removable media)
may use a deterministic hash of the path and must document the hash function used.

---

## 2. Query mini-syntax and AST

This section is the authoritative specification.  All three implementations (Go, TypeScript,
Kotlin) must parse the same query string into the same normalised AST.  The fixture file
[`fixtures/query-parsing.json`](./fixtures/query-parsing.json) encodes the canonical AST for
every case listed below and is the parity gate.

### Syntax rules

- **Whitespace** separates terms.  Adjacent terms are implicitly **AND**.
- **`OR`** (case-insensitive, as a standalone token) **or** `|` (pipe) joins adjacent
  AND-groups with **OR**.  **AND binds tighter than OR**:
  `a b OR c d` → `(a AND b) OR (c AND d)`.
- A **leading `-` or `!`** on a term negates it: `a -b` → `a AND NOT b`.
- **Double quotes** form a **phrase**: `"foo bar"` is one phrase node (spaces are literal).
- **`path:` prefix** scopes a term to the `path` field instead of the default `name` field:
  `path:src`, `path:"my docs"`, `path:*util*`.
- **Wildcards** `*` and `?`:
  - In **`wildcard` mode**: `*` matches any run of characters; `?` matches one character.
    A term that contains `*` or `?` produces a `term` node with `wildcard: true`.
  - In **`simple` mode**: `*` and `?` are **literal characters**; `wildcard` is always `false`.
- In **`regex` mode**: no tokenisation occurs.  The entire `query` string is treated as a
  regular expression against the `name` field.  Exception: if the query starts with `path:`,
  the remainder (after stripping `path:`) is a regex against the `path` field.  No
  AND/OR/NOT/phrase parsing applies in regex mode.

### AST node shapes

Each node is one of (discriminated by `op`):

| `op`     | Required fields                          | Notes |
|----------|------------------------------------------|-------|
| `"and"`  | `nodes` (array, ≥ 2 `AstNode`s)         | Nested ANDs are flattened |
| `"or"`   | `nodes` (array, ≥ 2 `AstNode`s)         | Children are AND-groups |
| `"not"`  | `node` (single `AstNode`)               | Wraps exactly one node |
| `"term"` | `field`, `value`, `wildcard`             | `field`: `"name"` or `"path"` |
| `"phrase"`| `field`, `value`                        | `field`: `"name"` or `"path"` |
| `"regex"` | `field`, `value`                        | `field`: `"name"` or `"path"` |

### Normalisation rules

- A single term parses to the bare leaf node — no wrapping `and`.
- Multiple AND'd terms produce one flat `and` node with N children (nested ANDs are merged).
- OR produces one `or` node whose children are the AND-groups (each child is a leaf, a
  `phrase`, or an `and` node).
- `not` always wraps exactly one node.

### Fixture cases (summary)

See [`fixtures/query-parsing.json`](./fixtures/query-parsing.json) for the full ASTs.

| # | Query | Mode | Top-level op |
|---|-------|------|--------------|
| 1 | `report` | simple | `term` |
| 2 | `annual report` | simple | `and` |
| 3 | `cat OR dog` | simple | `or` |
| 4 | `a b \| c d` | wildcard | `or` → two `and` children |
| 5 | `report -draft` | simple | `and` (with `not` child) |
| 6 | `report !draft` | wildcard | `and` (with `not` child) |
| 7 | `"final report"` | simple | `phrase` |
| 8 | `path:projects` | simple | `term` on `path` field |
| 9 | `path:"my docs"` | wildcard | `phrase` on `path` field |
| 10 | `inv*.pdf` | wildcard | `term`, `wildcard:true` |
| 11 | `inv*.pdf` | simple | `term`, `wildcard:false` |
| 12 | `path:*reports*` | wildcard | `term` on `path`, `wildcard:true` |
| 13 | `^budget_\d{4}\.xlsx$` | regex | `regex` on `name` |
| 14 | `path:.*/invoices/.*` | regex | `regex` on `path` |
| 15 | `path:src foo OR bar -baz` | wildcard | `or` → two `and` children |

---

## 3. Matching semantics (normative)

A query matches a file when the parsed AST matches the file's **name OR path** by default.
The `titleOnly` filter restricts matching to the file **name** only (under `titleOnly`, all
leaves — including `path:`-scoped ones — are evaluated against the name).
A `path:`-scoped term matches the path.
Ranking favors name matches over path-only matches.
All implementations (the Go companion and the Android app) MUST follow these semantics so
results are consistent across platforms.

### `caseSensitive` (optional, default `false`)

When `caseSensitive` is `false` (the default), term and phrase comparisons are
**case-insensitive**: `"Report"` matches `"report.pdf"`.  When `true`, comparisons are
**case-sensitive**: `"Report"` does NOT match `"report.pdf"`.

`regex` nodes are **unaffected** by `caseSensitive` — the regular expression pattern's own
inline flags (e.g. `(?i)`) control case for regex queries.

### `exactPhrase` (optional, default `false`)

When `exactPhrase` is `false` (the default), a multi-word query is **AND'd**: each word
must appear somewhere in the file's name or path, in any order.  When `true`, the **whole
query string** is treated as a single ordered phrase: the words must appear contiguous and
in order (e.g. `"annual report"` matches `annual report.pdf` but NOT `annual_report.pdf`).

`exactPhrase` is **ignored** in `regex` mode — the pattern is already the entire query.

---

## 4. Capabilities matrix

See [`fixtures/capabilities.json`](./fixtures/capabilities.json) for the five documented
platform scenarios:

| Scenario | `defaultIndexer` | Notes |
|----------|-----------------|-------|
| Linux KDE | `baloo` | plocate available for regex routing |
| Linux (plocate only) | `plocate` | No content search |
| Windows | `wsearch` | Everything, when installed, is preferred and serves regex natively |
| macOS | `spotlight` | Names, files inside matching folders, and contents on request, via `mdfind`; regex served from literal seeds (always `degraded`) |
| Android | `mediastore` | Reports `os: "android"`; no regex, no content |

> **Android detection:** Android devices report `os: "android"` in the `PingResponse`. The `defaultIndexer` is `"mediastore"` as a secondary signal.
