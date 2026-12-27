package index

import (
	"context"
	"strings"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// Candidate caps for one es invocation. Everything indexes the whole disk and
// answers in milliseconds, so the cap is generous; what it bounds is the stat
// call the companion makes per candidate afterwards.
const (
	everythingLimit  = "2000"
	everythingLimitN = 2000
)

// everythingMaxTerms bounds how many literals are ANDed in one lookup.
const everythingMaxTerms = 6

// EverythingIndexer queries Voidtools Everything via the es CLI. It supports
// native regex via es -r, making it the preferred regex-capable backend on
// Windows.
type EverythingIndexer struct {
	runner Runner
	// Bin is the resolved es binary path, selected at construction time.
	// Exported so tests can set it explicitly without PATH lookups.
	Bin string
	// Home, when set, is searched first. Everything covers every drive, so
	// without this pass a common word can fill the cap with files from
	// C:\Windows and Program Files before reaching the user's own. Detect sets
	// it to the user profile directory; it is empty by default.
	Home  string
	avail bool
}

// NewEverythingIndexer creates an EverythingIndexer using r for command
// execution. It resolves es / es.exe at construction time; Available() returns
// false if neither is on PATH.
func NewEverythingIndexer(r Runner) *EverythingIndexer {
	bin, ok := LookPath("es")
	if !ok {
		bin, ok = LookPath("es.exe")
	}
	return &EverythingIndexer{runner: r, Bin: bin, avail: ok}
}

func (e *EverythingIndexer) ID() string      { return "everything" }
func (e *EverythingIndexer) Name() string    { return "Everything" }
func (e *EverythingIndexer) Available() bool { return e.avail }

// Capabilities for Everything (Voidtools):
//   - BooleanOps: true     — space-separated terms are ANDed
//   - PrefixWildcard: true — glob wildcard support
//   - InfixWildcard: true  — glob wildcard support
//   - Regex: true          — native regex via es -r
//   - PathScope: true      — full paths are matched and returned
//   - Content: false       — Everything is a path/name index only
func (e *EverythingIndexer) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		BooleanOps:     true,
		PrefixWildcard: true,
		InfixWildcard:  true,
		Regex:          true,
		PathScope:      true,
		Content:        false,
	}
}

// everythingBaseArgs are passed on every invocation:
//
//	-full-path-and-name  print full paths whatever the Everything settings are
//	-match-path          match the whole path, not just the file name, as the
//	                     query semantics require (a term may match a folder)
//	-cp 65001            write UTF-8; the default is the console code page,
//	                     which mangles non-ASCII names
func everythingBaseArgs(limit string) []string {
	return []string{"-full-path-and-name", "-match-path", "-cp", "65001", "-n", limit}
}

// everythingTerms turns literals into es search arguments.
//
// es joins its arguments into an Everything search, where | ! < > : " are
// operators and a leading - or / would be read as a command-line switch.
// Each literal is therefore split on those characters and on whitespace, and
// the pieces are passed as separate terms. Everything ANDs terms, and every
// piece is a substring of a literal that must be present, so the result is
// still a superset of the true matches.
func everythingTerms(literals []string) []string {
	var terms []string
	for _, lit := range literals {
		for _, piece := range strings.FieldsFunc(lit, func(r rune) bool {
			return strings.ContainsRune(`|!<>:"`, r) || r == ' ' || r == '\t'
		}) {
			piece = strings.TrimLeft(piece, "-/")
			if piece != "" {
				terms = append(terms, piece)
			}
		}
	}
	return terms
}

// Query returns candidate FileResults from the Everything index.
//
// Regex mode: the pattern goes to es -r, which takes the next argument as the
// regex. Everything's regex dialect is not RE2: the common subset behaves the
// same, but RE2-only syntax ((?i), named groups, \p{…}) may match nothing
// there. The pipeline's RE2 matcher filters the candidates for precision but
// cannot add ones Everything left out.
//
// Substring mode: one lookup per OR branch with every positive literal of the
// branch as a term (first under Home, then everywhere).
func (e *EverythingIndexer) Query(ctx context.Context, ast query.Node, _ query.Mode, _ protocol.SearchRequest) ([]protocol.FileResult, bool, error) {
	if pat, ok := RegexPattern(ast); ok {
		args := append(everythingBaseArgs(everythingLimit), "-r", pat)
		out, err := e.runner.Run(ctx, e.Bin, args...)
		if err != nil {
			return normalizeAndDedupe(nil), false, err
		}
		paths := parseWinPaths(out)
		return normalizeAndDedupe(paths), len(paths) >= everythingLimitN, nil
	}

	var all []string
	degraded := false
	for _, branch := range ORBranches(ast) {
		terms := everythingTerms(PositiveLiterals(branch, everythingMaxTerms))
		if len(terms) == 0 {
			// No positive literal anchor (e.g. pure negation); skip this branch.
			continue
		}
		if e.Home != "" {
			args := append(append(everythingBaseArgs(everythingLimit), "-path", e.Home), terms...)
			if out, err := e.runner.Run(ctx, e.Bin, args...); err == nil {
				paths := parseWinPaths(out)
				degraded = degraded || len(paths) >= everythingLimitN
				all = append(all, paths...)
			}
		}
		out, err := e.runner.Run(ctx, e.Bin, append(everythingBaseArgs(everythingLimit), terms...)...)
		if err != nil {
			continue
		}
		paths := parseWinPaths(out)
		degraded = degraded || len(paths) >= everythingLimitN
		all = append(all, paths...)
	}
	return normalizeAndDedupe(all), degraded, nil
}
