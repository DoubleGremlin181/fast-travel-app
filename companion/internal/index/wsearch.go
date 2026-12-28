package index

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// wsearchLimit caps the number of index rows requested per invocation. Rows
// are ordered newest-first, so when the cap is hit it is the oldest matches
// that are left out.
const wsearchLimit = 500

// WindowsSearchIndexer queries the Windows Search index via PowerShell ADO
// (ADODB.Connection against Provider=Search.CollatorDSO).
type WindowsSearchIndexer struct {
	runner Runner
	// Bin is the resolved powershell binary path, selected at construction time.
	// Exported so tests can set it explicitly without PATH lookups.
	Bin   string
	avail bool
}

// NewWindowsSearchIndexer creates a WindowsSearchIndexer using r for command
// execution. It resolves powershell / powershell.exe at construction time.
func NewWindowsSearchIndexer(r Runner) *WindowsSearchIndexer {
	bin, ok := LookPath("powershell")
	if !ok {
		bin, ok = LookPath("powershell.exe")
	}
	return &WindowsSearchIndexer{runner: r, Bin: bin, avail: ok}
}

func (w *WindowsSearchIndexer) ID() string      { return "wsearch" }
func (w *WindowsSearchIndexer) Name() string    { return "Windows Search" }
func (w *WindowsSearchIndexer) Available() bool { return w.avail }

// Capabilities for Windows Search:
//   - BooleanOps: true     — the SQL dialect has AND/OR/NOT
//   - PrefixWildcard: true — LIKE 'foo%'
//   - InfixWildcard: true  — LIKE '%foo%'
//   - Regex: true          — no native regex, but served like plocate does:
//     literal seeds narrow the candidates and the pipeline's RE2 matcher
//     filters them (always reported as degraded)
//   - PathScope: true      — rows carry full paths
//   - Content: true        — CONTAINS() over indexed file contents
func (w *WindowsSearchIndexer) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		BooleanOps:     true,
		PrefixWildcard: true,
		InfixWildcard:  true,
		Regex:          true,
		PathScope:      true,
		Content:        true,
	}
}

// psString returns a PowerShell expression that evaluates to s.
//
// The text is passed as UTF-16 code units, never as quoted text, so nothing in
// it can end a string literal and run as script. Quote doubling is not enough
// for that: PowerShell also accepts the typographic quotes ‘ ’ ‚ ‛ as string
// delimiters, and a name like "John’s notes" is an everyday search.
func psString(s string) string {
	units := utf16.Encode([]rune(s))
	if len(units) == 0 {
		return "''"
	}
	parts := make([]string, len(units))
	for i, u := range units {
		parts[i] = strconv.Itoa(int(u))
	}
	return "(-join [char[]](" + strings.Join(parts, ",") + "))"
}

// wsearchScript wraps a WHERE predicate, built in PowerShell from $q, into the
// full query script. where is PowerShell source producing the predicate text;
// it is one of the two constants below, never user input.
//
// Each row prints "<System.ItemUrl>\t<System.ItemPathDisplay>". The URL is the
// real location; the display path is localised ("C:\Benutzer\…" on a German
// system) and may not exist on disk, so it is only a fallback.
// SCOPE='file:' keeps mail, contacts and other non-file items out of the rows.
// Output is forced to UTF-8: Windows PowerShell otherwise writes the OEM code
// page and mangles non-ASCII names.
func wsearchScript(seed, where string, limit int) []string {
	script := "[Console]::OutputEncoding=[Text.Encoding]::UTF8; " +
		"$q=" + psString(seed) + "; " +
		where + " " +
		"$conn=New-Object -ComObject ADODB.Connection; " +
		"$conn.Open('Provider=Search.CollatorDSO;Extended Properties=''Application=Windows'''); " +
		fmt.Sprintf(`$sql="SELECT TOP %d System.ItemUrl, System.ItemPathDisplay FROM SystemIndex WHERE SCOPE='file:' AND $p ORDER BY System.DateModified DESC"; `, limit) +
		"$rs=$conn.Execute($sql); " +
		"while(-not $rs.EOF){ Write-Output ([string]$rs.Fields.Item(0).Value + \"`t\" + [string]$rs.Fields.Item(1).Value); $rs.MoveNext() }; " +
		"$conn.Close()"
	return []string{"-NoProfile", "-NonInteractive", "-Command", script}
}

// File name contains $q. In a LIKE pattern [ % _ are wildcards and are
// bracket-escaped; ' is doubled for the SQL string.
const wsearchNameWhere = `$l=$q.Replace('[','[[]').Replace('%','[%]').Replace('_','[_]').Replace("'","''"); $p="System.FileName LIKE '%$l%'";`

// Indexed contents contain $q as a phrase. CONTAINS has no escape for a double
// quote inside its phrase, so those become spaces.
const wsearchContentWhere = `$l=$q.Replace('"',' ').Replace("'","''"); $p="CONTAINS('""$l""')";`

// buildWSearchCommand returns the powershell args for "file name contains seed".
func buildWSearchCommand(seed string, limit int) []string {
	return wsearchScript(seed, wsearchNameWhere, limit)
}

// buildWSearchContentCommand returns the powershell args for "indexed contents
// contain seed".
func buildWSearchContentCommand(seed string, limit int) []string {
	return wsearchScript(seed, wsearchContentWhere, limit)
}

// Query returns candidate FileResults from the Windows Search index.
//
// Substring mode: one name query per OR branch, seeded with the branch's
// longest literal that is not scoped to the path. When the request asks for
// contents, a second, best-effort query looks inside files; only the seed is
// checked there, so a multi-word query can over-match on contents.
//
// Regex mode: RegexSeeds supplies literal seeds, queried as name substrings.
// A pattern with no usable literal cannot be served from this index and
// returns nothing. Always degraded.
func (w *WindowsSearchIndexer) Query(ctx context.Context, ast query.Node, _ query.Mode, req protocol.SearchRequest) ([]protocol.FileResult, bool, error) {
	if pat, ok := RegexPattern(ast); ok {
		seeds, broad := RegexSeeds(pat)
		if broad {
			return normalizeAndDedupe(nil), true, nil
		}
		var all []string
		for _, seed := range seeds {
			if out, err := w.runner.Run(ctx, w.Bin, buildWSearchCommand(seed, wsearchLimit)...); err == nil {
				all = append(all, parseWinPaths(out)...)
			}
		}
		return normalizeAndDedupe(all), true, nil
	}

	var all, inContent []string
	degraded := false
	for _, branch := range ORBranches(ast) {
		if seed, ok := NameSeed(branch); ok {
			if out, err := w.runner.Run(ctx, w.Bin, buildWSearchCommand(seed, wsearchLimit)...); err == nil {
				paths, rows := parseWinRows(out)
				if rows >= wsearchLimit {
					// Cap hit: older matches were left out.
					degraded = true
				}
				all = append(all, paths...)
			}
		}
		if req.Filters.Content {
			if seed, ok := PositiveSeed(branch); ok {
				if out, err := w.runner.Run(ctx, w.Bin, buildWSearchContentCommand(seed, wsearchLimit)...); err == nil {
					inContent = append(inContent, parseWinPaths(out)...)
				}
			}
		}
	}

	results := normalizeAndDedupe(all)
	if len(inContent) > 0 {
		seen := make(map[string]struct{}, len(results))
		for _, r := range results {
			seen[r.Path] = struct{}{}
		}
		for _, r := range normalizeAndDedupe(inContent) {
			if _, dup := seen[r.Path]; dup {
				continue
			}
			r.MatchedContent = true
			results = append(results, r)
		}
	}
	return results, degraded, nil
}

// parseWinPaths reads line-oriented stdout from es or the Windows Search
// script and returns the candidate paths.
func parseWinPaths(out []byte) []string {
	paths, _ := parseWinRows(out)
	return paths
}

// parseWinRows is parseWinPaths that also reports how many rows there were.
//
// A row is either one path (es), or "<file: URL>\t<display path>" (Windows
// Search). For the latter both spellings become candidates — the URL's first —
// and the caller's stat keeps whichever exists.
func parseWinRows(out []byte) (paths []string, rows int) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		rows++
		url, display, isRow := strings.Cut(line, "\t")
		if !isRow {
			paths = append(paths, strings.TrimSpace(line))
			continue
		}
		fromURL := fileURLToPath(url)
		if fromURL != "" {
			paths = append(paths, fromURL)
		}
		if display = strings.TrimSpace(display); display != "" && display != fromURL {
			paths = append(paths, display)
		}
	}
	return paths, rows
}

// fileURLToPath converts a Windows Search item URL ("file:C:/Users/me/a.txt",
// "file://server/share/a.txt") to a native path, or "" if it is not one.
func fileURLToPath(u string) string {
	u = strings.TrimSpace(u)
	if len(u) < 5 || !strings.EqualFold(u[:5], "file:") {
		return ""
	}
	return filepath.FromSlash(u[5:])
}
