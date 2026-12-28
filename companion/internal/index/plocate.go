package index

import (
	"bufio"
	"bytes"
	"context"
	"strings"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// plocateLimit is the candidate cap passed to plocate as a CLI argument.
// The pipeline paginates the final result set, so 500 is a reasonable ceiling.
// plocateLimitN is the numeric equivalent used to detect a cap hit (Bug C).
const (
	plocateLimit  = "500"
	plocateLimitN = 500
)

// plocateHomeLimit caps the home-directory pass (see PlocateIndexer.Home). It
// is larger than the whole-disk cap because this is where the files a person
// is looking for live, and a home directory still holds plenty of cache and
// dependency folders that the pipeline ranks down afterwards.
const (
	plocateHomeLimit  = "2000"
	plocateHomeLimitN = 2000
)

// PlocateIndexer queries the plocate (or locate) mlocate-compatible database.
// It prefers the plocate binary and falls back to locate.
type PlocateIndexer struct {
	runner Runner
	// Bin is the resolved binary path selected at construction time.
	// Exported so callers and tests can verify which binary was chosen.
	Bin string
	// Home, when set, is searched first and with a larger cap. The locate
	// database covers the whole disk in directory order, so a common word can
	// fill the whole-disk cap with system files before reaching /home; without
	// this pass the user's own documents may never become candidates. Detect
	// sets it to the user's home directory; it is empty by default.
	Home  string
	avail bool
}

// NewPlocateIndexer creates a PlocateIndexer using r for command execution.
// It resolves the binary once at construction (plocate preferred over locate);
// Available() returns false if neither is on PATH.
func NewPlocateIndexer(r Runner) *PlocateIndexer {
	bin, ok := LookPath("plocate")
	if !ok {
		bin, ok = LookPath("locate")
	}
	return &PlocateIndexer{runner: r, Bin: bin, avail: ok}
}

func (p *PlocateIndexer) ID() string      { return "plocate" }
func (p *PlocateIndexer) Name() string    { return "plocate" }
func (p *PlocateIndexer) Available() bool { return p.avail }

// Capabilities for plocate:
//   - BooleanOps: false  — plocate matches one pattern at a time
//   - PrefixWildcard: true — plocate accepts glob patterns
//   - InfixWildcard: true  — plocate accepts glob patterns
//   - Regex: true          — regex queries handled via literal-seed substring fallback
//   - PathScope: true      — plocate always matches on the full path
//   - Content: false       — plocate is a path-name index only
func (p *PlocateIndexer) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		BooleanOps:     false,
		PrefixWildcard: true,
		InfixWildcard:  true,
		Regex:          true,
		PathScope:      true,
		Content:        false,
	}
}

// Query returns candidate FileResults from the plocate index.
//
// Regex mode: plocate's --regexp flag speaks POSIX BRE, which is incompatible
// with Go RE2 syntax (\d, {n}, (?:…), (?i) etc.). Passing a raw RE2 pattern to
// --regexp causes plocate to under-return, silently dropping true matches before
// the pipeline's RE2 matcher sees them.
//
// Instead, RegexSeeds extracts the longest recall-safe literal substring(s) from
// the pattern and issues ordinary substring queries:
//   - If seeds are found, one substring query per seed; results are unioned.
//   - If the pattern has no required literal of length ≥ 2 (broad=true), a single
//     "/" query is used — every absolute path contains "/" — capping the candidate
//     set at plocateLimit entries for the RE2 matcher to filter.
//
// degraded=true for all regex queries: results are a candidate superset, not a
// definitive index match.
//
// Substring mode: for each OR branch that has a positive literal seed, issues
// one `<bin> -i -l 500 -- <seed>` call (case-insensitive substring match on
// the full path). Results across branches are unioned. A branch with no
// positive seed (e.g. pure negation) is skipped — no index seed exists.
//
// All paths from stdout are normalized and deduplicated. Paths that fail
// Normalize (stale index entries) are silently dropped.
func (p *PlocateIndexer) Query(ctx context.Context, ast query.Node, _ query.Mode, req protocol.SearchRequest) ([]protocol.FileResult, bool, error) {
	// Every match lies under pathPrefix, so it can narrow the lookup too.
	var scope []string
	if prefix := req.Filters.PathPrefix; prefix != "" {
		scope = []string{prefix}
	}

	if pat, ok := RegexPattern(ast); ok {
		seeds, broad := RegexSeeds(pat)
		if broad {
			// No required literal ≥ 2 chars: fall back to a capped whole-index scan
			// using "/" as the seed (every absolute path contains "/"). The RE2
			// matcher in the pipeline performs precision filtering over this superset.
			seeds = []string{"/"}
		}
		var all []string
		for _, seed := range seeds {
			paths, _ := p.candidates(ctx, append([]string{seed}, scope...))
			all = append(all, paths...)
		}
		// degraded=true: results are candidates from a substring superset query,
		// not a true regex index match. The pipeline matcher filters for precision.
		return normalizeAndDedupe(all), true, nil
	}

	// Substring mode: one lookup per OR branch, requiring all of the branch's
	// literals at once.
	var all []string
	degraded := false
	for _, branch := range ORBranches(ast) {
		literals := PositiveLiterals(branch, plocateMaxPatterns)
		if len(literals) == 0 {
			// No positive literal anchor (e.g. pure negation); skip this branch.
			continue
		}
		paths, capped := p.candidates(ctx, append(literals, scope...))
		if capped {
			// Cap hit: the index returned exactly the limit, so results may be
			// incomplete. Signal degraded so the count is not presented as exact.
			degraded = true
		}
		all = append(all, paths...)
	}
	return normalizeAndDedupe(all), degraded, nil
}

// plocateMaxPatterns bounds how many literals are ANDed in one lookup.
const plocateMaxPatterns = 6

// candidates returns the paths containing every literal (case-insensitively):
// first those under Home, when it is set, then those anywhere on disk. capped
// reports whether either lookup filled its limit.
//
// A lookup that fails counts as "no results": locate exits non-zero when
// nothing matches, which is not an error for a search.
func (p *PlocateIndexer) candidates(ctx context.Context, literals []string) (paths []string, capped bool) {
	patterns := make([]string, len(literals))
	for i, l := range literals {
		patterns[i] = plocatePattern(l)
	}
	base := []string{"-i"}
	if len(patterns) > 1 {
		base = append(base, "-A") // a path must match every pattern
	}
	if p.Home != "" {
		home := plocatePattern(strings.TrimRight(p.Home, "/") + "/")
		args := append([]string{"-i", "-A", "-l", plocateHomeLimit, "--"}, append(append([]string(nil), patterns...), home)...)
		if out, err := p.runner.Run(ctx, p.Bin, args...); err == nil {
			paths = parsePlocatePaths(out)
			capped = len(paths) >= plocateHomeLimitN
		}
	}
	args := append(append(base, "-l", plocateLimit, "--"), patterns...)
	out, err := p.runner.Run(ctx, p.Bin, args...)
	if err != nil {
		return paths, capped
	}
	all := parsePlocatePaths(out)
	return append(paths, all...), capped || len(all) >= plocateLimitN
}

// plocatePattern turns a literal into a locate pattern that matches it as a
// substring. locate treats a pattern without glob metacharacters that way
// already; one containing '*', '?', '[' or '\\' is instead a glob that must
// match the whole path, so those are escaped and the result wrapped in '*'.
func plocatePattern(literal string) string {
	if !strings.ContainsAny(literal, `*?[\`) {
		return literal
	}
	var sb strings.Builder
	sb.WriteByte('*')
	for _, r := range literal {
		switch r {
		case '*', '?', '[', '\\':
			sb.WriteByte('\\')
		}
		sb.WriteRune(r)
	}
	sb.WriteByte('*')
	return sb.String()
}

// parsePlocatePaths reads plocate stdout: one absolute path per line.
// Blank and whitespace-only lines are ignored.
func parsePlocatePaths(out []byte) []string {
	var paths []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			paths = append(paths, line)
		}
	}
	return paths
}
