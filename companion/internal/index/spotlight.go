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

// Capabilities for Spotlight:
//   - BooleanOps: true     — the metadata query language has &&, || and !
//   - PrefixWildcard: true — "foo*" patterns
//   - InfixWildcard: true  — "*foo*" patterns
//   - Regex: true          — no native regex, but served the same way plocate
//     serves it: literal seeds narrow the candidates and the pipeline's RE2
//     matcher filters them (always reported as degraded)
//   - PathScope: true      — -onlyin restricts a query to a directory
//   - Content: true        — kMDItemTextContent, when the request asks for it
func (s *SpotlightIndexer) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		BooleanOps:     true,
		PrefixWildcard: true,
		InfixWildcard:  true,
		Regex:          true,
		PathScope:      true,
		Content:        true,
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

// spotlightFolderQuery matches folders whose name contains seed.
func spotlightFolderQuery(seed string) string {
	return `kMDItemContentTypeTree == "public.folder" && ` + spotlightNameQuery(seed)
}

// spotlightContentQuery compiles a branch of the query AST into a metadata
// query over file text (kMDItemTextContent), which Spotlight matches by word.
// ok is false when the branch has no positive leaf to search for.
//
// Unlike the name pass, this encodes the whole branch — AND, OR and negated
// leaves — because the pipeline cannot re-check file contents itself.
func spotlightContentQuery(branch query.Node) (q string, ok bool) {
	positive := false
	var compile func(n query.Node, negated bool) string
	compile = func(n query.Node, negated bool) string {
		switch n.Op {
		case "and", "or":
			joiner := " && "
			if n.Op == "or" {
				joiner = " || "
			}
			var parts []string
			for _, child := range n.Nodes {
				if c := compile(child, negated); c != "" {
					parts = append(parts, c)
				}
			}
			if len(parts) == 0 {
				return ""
			}
			return "(" + strings.Join(parts, joiner) + ")"
		case "not":
			if n.Node == nil || (n.Node.Op != "term" && n.Node.Op != "phrase") {
				return "" // only leaves can be negated in the query language
			}
			return compile(*n.Node, !negated)
		case "term", "phrase":
			if n.Value == "" {
				return ""
			}
			value := spotlightEscape(n.Value)
			if n.Wildcard != nil && *n.Wildcard {
				// Keep the user's wildcards. Spotlight has no single-character
				// wildcard, so '?' widens to '*'.
				value = strings.NewReplacer(`\*`, `*`, `\?`, `*`).Replace(value)
			}
			op := "=="
			if negated {
				op = "!="
			} else {
				positive = true
			}
			return `kMDItemTextContent ` + op + ` "` + value + `"cd`
		default:
			return ""
		}
	}
	q = compile(branch, false)
	if q == "" || !positive {
		return "", false
	}
	return q, true
}

// buildSpotlightArgs returns the mdfind argv for a metadata query. -0 makes
// mdfind NUL-terminate each path, so paths containing newlines survive. When
// onlyIn is non-empty the search is restricted to that directory tree.
func buildSpotlightArgs(q, onlyIn string) []string {
	args := []string{"-0"}
	if onlyIn != "" {
		args = append(args, "-onlyin", onlyIn)
	}
	return append(args, q)
}

// Folder pass limits: how many matching folders are expanded, how many of each
// folder's files are listed, and the shortest seed worth expanding (a one- or
// two-letter seed matches far too many folders to be useful).
const (
	spotlightFolderLimit     = 10
	spotlightFolderFileLimit = 100
	spotlightFolderMinSeed   = 3
)

// Query returns candidate FileResults from the Spotlight index.
//
// Substring mode runs up to three passes per OR branch:
//
//  1. Name: files and folders whose name contains the branch's literal seed
//     (case- and diacritic-insensitive, so a superset of what the pipeline
//     matcher accepts).
//  2. Folder: Spotlight cannot query a file's full path, so a file inside
//     "Tax 2024/" is invisible to a name query for "tax". This pass finds
//     folders whose name matches and lists what is inside them, which gives
//     the pipeline the path-only matches every other backend returns. Skipped
//     for titleOnly requests and very short seeds.
//  3. Content: only when the request asks for it (filters.content). Results
//     carry MatchedContent so the pipeline keeps them without a name match.
//
// Regex mode: Spotlight has no regex operator. RegexSeeds extracts recall-safe
// literal seeds from the pattern; each is queried as a name substring. A
// pattern with no usable literal falls back to a capped match-everything
// query. degraded is always true for regex: the results are a candidate
// superset. Regex never searches contents.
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
			paths, err := s.run(ctx, spotlightNameQuery(seed), onlyIn, spotlightLimit)
			if err != nil {
				return nil, true, err
			}
			all = append(all, paths...)
		}
		return normalizeAndDedupe(all), true, nil
	}

	var named, inContent []string
	degraded := false
	for _, branch := range ORBranches(ast) {
		if seed, ok := PositiveSeed(branch); ok {
			paths, err := s.run(ctx, spotlightNameQuery(seed), onlyIn, spotlightLimit)
			if err == nil {
				if len(paths) >= spotlightLimit {
					// Cap hit: more matches may exist than were read.
					degraded = true
				}
				named = append(named, paths...)
			}
			if !req.Filters.TitleOnly && len([]rune(seed)) >= spotlightFolderMinSeed {
				named = append(named, s.insideMatchingFolders(ctx, seed, onlyIn)...)
			}
		}
		if req.Filters.Content {
			if q, ok := spotlightContentQuery(branch); ok {
				paths, err := s.run(ctx, q, onlyIn, spotlightLimit)
				if err == nil {
					if len(paths) >= spotlightLimit {
						degraded = true
					}
					inContent = append(inContent, paths...)
				}
			}
		}
	}

	results := normalizeAndDedupe(named)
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

// insideMatchingFolders lists files under folders whose name contains seed.
// Failures are ignored: this pass only adds candidates.
func (s *SpotlightIndexer) insideMatchingFolders(ctx context.Context, seed, onlyIn string) []string {
	folders, err := s.run(ctx, spotlightFolderQuery(seed), onlyIn, spotlightFolderLimit)
	if err != nil {
		return nil
	}
	var all []string
	for _, folder := range folders {
		paths, err := s.run(ctx, spotlightNameQuery(""), folder, spotlightFolderFileLimit)
		if err == nil {
			all = append(all, paths...)
		}
	}
	return all
}

// run executes one mdfind query and returns at most limit paths.
func (s *SpotlightIndexer) run(ctx context.Context, q, onlyIn string, limit int) ([]string, error) {
	args := buildSpotlightArgs(q, onlyIn)
	var out []byte
	var err error
	if cr, ok := s.runner.(CappedRunner); ok {
		out, err = cr.RunCapped(ctx, limit, 0, s.Bin, args...)
	} else {
		out, err = s.runner.Run(ctx, s.Bin, args...)
	}
	if err != nil {
		return nil, err
	}
	paths := parseNULPaths(out)
	if len(paths) > limit {
		paths = paths[:limit]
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
