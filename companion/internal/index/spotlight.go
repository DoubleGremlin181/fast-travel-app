package index

import (
	"bytes"
	"context"
	"os"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// spotlightLimit caps the number of candidate paths read from one mdfind
// invocation. mdfind has no result-limit flag, so the cap is enforced by the
// runner (see CappedRunner): reading stops, and the process is killed, once
// this many records have arrived.
const spotlightLimit = 500

// CappedRunner is an optional Runner extension for tools that cannot limit
// their own output. RunCapped returns at most maxRecords sep-terminated records
// of stdout and stops the process once that many have been read.
type CappedRunner interface {
	RunCapped(ctx context.Context, maxRecords int, sep byte, name string, args ...string) (stdout []byte, err error)
}

// SpotlightIndexer queries the macOS Spotlight index via the mdfind CLI, which
// ships with every macOS install. It is inert on hosts without mdfind.
type SpotlightIndexer struct {
	runner Runner
	// Bin is the resolved mdfind binary path, selected at construction time.
	// Exported so tests can set it explicitly without PATH lookups.
	Bin   string
	avail bool
}

// NewSpotlightIndexer creates a SpotlightIndexer using r for command execution.
// It resolves mdfind at construction time; Available() returns false when it is
// not on PATH (i.e. everywhere except macOS).
func NewSpotlightIndexer(r Runner) *SpotlightIndexer {
	bin, ok := LookPath("mdfind")
	return &SpotlightIndexer{runner: r, Bin: bin, avail: ok}
}

func (s *SpotlightIndexer) ID() string      { return "spotlight" }
func (s *SpotlightIndexer) Name() string    { return "Spotlight" }
func (s *SpotlightIndexer) Available() bool { return s.avail }

// Capabilities for Spotlight (as queried here, by file name):
//   - BooleanOps: true     — the metadata query language has &&, || and !
//   - PrefixWildcard: true — "foo*" patterns
//   - InfixWildcard: true  — "*foo*" patterns
//   - Regex: true          — no native regex, but served the same way plocate
//     serves it: literal seeds narrow the candidates and the pipeline's RE2
//     matcher filters them (always reported as degraded)
//   - PathScope: true      — -onlyin restricts a query to a directory
//   - Content: false       — only kMDItemFSName is queried, not file content
func (s *SpotlightIndexer) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		BooleanOps:     true,
		PrefixWildcard: true,
		InfixWildcard:  true,
		Regex:          true,
		PathScope:      true,
		Content:        false,
	}
}

// spotlightEscape escapes s for use inside a double-quoted value of a
// Spotlight metadata query. Backslash and the double quote would end or
// corrupt the string; '*' and '?' are wildcards and must match literally.
func spotlightEscape(s string) string {
	var sb strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '"', '*', '?':
			sb.WriteByte('\\')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// spotlightNameQuery returns the metadata query matching files whose name
// contains seed, ignoring case and diacritics ("cd"). An empty seed matches
// every indexed file.
func spotlightNameQuery(seed string) string {
	if seed == "" {
		return `kMDItemFSName == "*"`
	}
	return `kMDItemFSName == "*` + spotlightEscape(seed) + `*"cd`
}

// buildSpotlightArgs returns the mdfind argv for a file-name query. -0 makes
// mdfind NUL-terminate each path, so paths containing newlines survive. When
// onlyIn is non-empty the search is restricted to that directory tree.
func buildSpotlightArgs(seed, onlyIn string) []string {
	args := []string{"-0"}
	if onlyIn != "" {
		args = append(args, "-onlyin", onlyIn)
	}
	return append(args, spotlightNameQuery(seed))
}

// Query returns candidate FileResults from the Spotlight index.
//
// Substring mode: for each OR branch with a positive literal seed, issues one
// file-name query and unions the results. The match is case- and
// diacritic-insensitive, so it is a superset of what the pipeline matcher
// accepts.
//
// Regex mode: Spotlight has no regex operator. RegexSeeds extracts recall-safe
// literal seeds from the pattern; each is queried as a substring. A pattern
// with no usable literal falls back to a capped match-everything query.
// degraded is always true for regex: the results are a candidate superset.
//
// The request's pathPrefix filter is pushed down with -onlyin when it names an
// existing directory; the pipeline applies the filter again either way.
func (s *SpotlightIndexer) Query(ctx context.Context, ast query.Node, _ query.Mode, req protocol.SearchRequest) ([]protocol.FileResult, bool, error) {
	onlyIn := ""
	if p := req.Filters.PathPrefix; p != "" {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			onlyIn = p
		}
	}

	if pat, ok := RegexPattern(ast); ok {
		seeds, broad := RegexSeeds(pat)
		if broad {
			seeds = []string{""}
		}
		var all []string
		for _, seed := range seeds {
			paths, err := s.run(ctx, seed, onlyIn)
			if err != nil {
				return nil, true, err
			}
			all = append(all, paths...)
		}
		return normalizeAndDedupe(all), true, nil
	}

	var all []string
	degraded := false
	for _, branch := range ORBranches(ast) {
		seed, ok := PositiveSeed(branch)
		if !ok {
			// No positive literal anchor (e.g. pure negation); skip this branch.
			continue
		}
		paths, err := s.run(ctx, seed, onlyIn)
		if err != nil {
			continue
		}
		if len(paths) >= spotlightLimit {
			// Cap hit: more matches may exist than were read.
			degraded = true
		}
		all = append(all, paths...)
	}
	return normalizeAndDedupe(all), degraded, nil
}

// run executes one mdfind query and returns at most spotlightLimit paths.
func (s *SpotlightIndexer) run(ctx context.Context, seed, onlyIn string) ([]string, error) {
	args := buildSpotlightArgs(seed, onlyIn)
	var out []byte
	var err error
	if cr, ok := s.runner.(CappedRunner); ok {
		out, err = cr.RunCapped(ctx, spotlightLimit, 0, s.Bin, args...)
	} else {
		out, err = s.runner.Run(ctx, s.Bin, args...)
	}
	if err != nil {
		return nil, err
	}
	paths := parseNULPaths(out)
	if len(paths) > spotlightLimit {
		paths = paths[:spotlightLimit]
	}
	return paths, nil
}

// parseNULPaths splits mdfind -0 output into paths, dropping empty records.
//
// Paths are converted to NFC. macOS often stores names decomposed ("e" plus a
// combining accent) while a query typed in the browser is precomposed, so
// without this the pipeline matcher would reject accented names that Spotlight
// itself matched. APFS and HFS+ resolve either form to the same file, so the
// NFC path still stats and opens.
func parseNULPaths(out []byte) []string {
	var paths []string
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) > 0 {
			paths = append(paths, norm.NFC.String(string(rec)))
		}
	}
	return paths
}
