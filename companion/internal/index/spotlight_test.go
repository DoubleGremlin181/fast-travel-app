package index_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// --- SpotlightIndexer tests ---
//
// mdfind is invoked as `mdfind -0 [-onlyin DIR] <metadata query>` and prints
// NUL-terminated absolute paths.

func newSpotlight(fr index.Runner) *index.SpotlightIndexer {
	idx := index.NewSpotlightIndexer(fr)
	idx.Bin = "mdfind"
	return idx
}

// nameOnly is a titleOnly request, which limits Spotlight to its name pass.
func nameOnly() protocol.SearchRequest {
	req := protocol.SearchRequest{}
	req.Filters.TitleOnly = true
	return req
}

// mdfindFake answers by query: outputs maps "<onlyin>|<query>" to stdout.
type mdfindFake struct {
	outputs map[string]string
	calls   []string
}

func (m *mdfindFake) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	onlyIn := ""
	for i, a := range args {
		if a == "-onlyin" && i+1 < len(args) {
			onlyIn = args[i+1]
		}
	}
	key := onlyIn + "|" + args[len(args)-1]
	m.calls = append(m.calls, key)
	return []byte(m.outputs[key]), nil
}

func nulJoin(paths ...string) string {
	return strings.Join(paths, "\x00") + "\x00"
}

func mustParse(t *testing.T, q string, mode query.Mode) query.Node {
	t.Helper()
	ast, err := query.Parse(q, mode)
	if err != nil {
		t.Fatalf("parse %q: %v", q, err)
	}
	return ast
}

func TestSpotlight_IdentityAndCapabilities(t *testing.T) {
	idx := newSpotlight(&fakeRunner{})
	if idx.ID() != "spotlight" || idx.Name() != "Spotlight" {
		t.Errorf("ID=%q Name=%q", idx.ID(), idx.Name())
	}
	want := protocol.Capabilities{
		BooleanOps: true, PrefixWildcard: true, InfixWildcard: true,
		Regex: true, PathScope: true, Content: true,
	}
	if got := idx.Capabilities(); got != want {
		t.Errorf("Capabilities=%+v want %+v", got, want)
	}
}

func TestSpotlight_SubstringQuery(t *testing.T) {
	dir := t.TempDir()
	hit := filepath.Join(dir, "Quarterly Report.pdf")
	writeTestFile(t, hit)
	stale := filepath.Join(dir, "gone-report.txt")

	fr := &fakeRunner{stdouts: []string{nulJoin(hit, stale, hit)}}
	idx := newSpotlight(fr)

	got, degraded, err := idx.Query(context.Background(), mustParse(t, "report", query.ModeSimple), query.ModeSimple, nameOnly())
	if err != nil {
		t.Fatal(err)
	}
	if degraded {
		t.Error("degraded should be false below the cap")
	}
	if len(got) != 1 || got[0].Path != hit {
		t.Fatalf("results=%+v want only %s (stale dropped, duplicate removed)", got, hit)
	}
	if len(fr.calls) != 1 {
		t.Fatalf("calls=%d want 1", len(fr.calls))
	}
	wantArgs := []string{"-0", `kMDItemFSName == "*report*"cd`}
	if fr.calls[0].name != "mdfind" || strings.Join(fr.calls[0].args, "|") != strings.Join(wantArgs, "|") {
		t.Errorf("call=%+v want mdfind %q", fr.calls[0], wantArgs)
	}
}

func TestSpotlight_EscapesQueryMetacharacters(t *testing.T) {
	fr := &fakeRunner{}
	idx := newSpotlight(fr)
	// A phrase keeps its quote, backslash and wildcard characters literal.
	ast := query.Node{Op: "phrase", Field: "name", Value: `a"b\c*d?e`}
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, nameOnly()); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 1 {
		t.Fatalf("calls=%d want 1", len(fr.calls))
	}
	q := fr.calls[0].args[len(fr.calls[0].args)-1]
	// PositiveSeed splits on wildcards, so the seed is the longest fragment.
	want := `kMDItemFSName == "*a\"b\\c*"cd`
	if q != want {
		t.Errorf("query=%s want %s", q, want)
	}
}

func TestSpotlight_OneQueryPerORBranch_SkipsPureNegation(t *testing.T) {
	fr := &fakeRunner{}
	idx := newSpotlight(fr)
	ast := mustParse(t, "alpha OR beta", query.ModeSimple)
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, nameOnly()); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls=%d want 2 (one per OR branch)", len(fr.calls))
	}

	fr2 := &fakeRunner{}
	idx2 := newSpotlight(fr2)
	neg := query.Node{Op: "not", Node: &query.Node{Op: "term", Field: "name", Value: "x"}}
	if _, _, err := idx2.Query(context.Background(), neg, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr2.calls) != 0 {
		t.Errorf("pure negation must not query the index, got %d calls", len(fr2.calls))
	}
}

func TestSpotlight_PathPrefixPushedDownOnlyForDirectories(t *testing.T) {
	dir := t.TempDir()
	ast := mustParse(t, "notes", query.ModeSimple)

	fr := &fakeRunner{}
	req := protocol.SearchRequest{}
	req.Filters.PathPrefix = dir
	if _, _, err := newSpotlight(fr).Query(context.Background(), ast, query.ModeSimple, req); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(fr.calls[0].args, "|")
	want := strings.Join([]string{"-0", "-onlyin", dir, `kMDItemFSName == "*notes*"cd`}, "|")
	if got != want {
		t.Errorf("args=%s want %s", got, want)
	}

	// A prefix that is not an existing directory is left to the pipeline filter.
	fr2 := &fakeRunner{}
	req.Filters.PathPrefix = filepath.Join(dir, "partial-na")
	if _, _, err := newSpotlight(fr2).Query(context.Background(), ast, query.ModeSimple, req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(fr2.calls[0].args, "|"), "-onlyin") {
		t.Errorf("-onlyin must not be used for a non-directory prefix: %v", fr2.calls[0].args)
	}
}

func TestSpotlight_CapHitIsDegradedAndTruncated(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for i := 0; i < 510; i++ {
		p := filepath.Join(dir, fmt.Sprintf("doc-%03d.txt", i))
		writeTestFile(t, p)
		paths = append(paths, p)
	}
	fr := &fakeRunner{stdouts: []string{nulJoin(paths...)}}
	got, degraded, err := newSpotlight(fr).Query(context.Background(), mustParse(t, "doc", query.ModeSimple), query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !degraded {
		t.Error("degraded must be true when the cap is reached")
	}
	if len(got) != 500 {
		t.Errorf("results=%d want 500", len(got))
	}
}

func TestSpotlight_RegexUsesLiteralSeedsAndIsDegraded(t *testing.T) {
	dir := t.TempDir()
	hit := filepath.Join(dir, "invoice-2024.pdf")
	writeTestFile(t, hit)
	fr := &fakeRunner{stdouts: []string{nulJoin(hit)}}
	ast := mustParse(t, `invoice-\d{4}`, query.ModeRegex)
	got, degraded, err := newSpotlight(fr).Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !degraded {
		t.Error("regex must always be degraded (candidate superset)")
	}
	if len(got) != 1 {
		t.Fatalf("results=%d want 1", len(got))
	}
	q := fr.calls[0].args[len(fr.calls[0].args)-1]
	if q != `kMDItemFSName == "*invoice-*"cd` {
		t.Errorf("query=%s", q)
	}
}

func TestSpotlight_BroadRegexMatchesEverything(t *testing.T) {
	fr := &fakeRunner{}
	ast := mustParse(t, `^\d+$`, query.ModeRegex)
	_, degraded, err := newSpotlight(fr).Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !degraded {
		t.Error("broad regex must be degraded")
	}
	if len(fr.calls) != 1 || fr.calls[0].args[len(fr.calls[0].args)-1] != `kMDItemFSName == "*"` {
		t.Errorf("calls=%+v want one match-everything query", fr.calls)
	}
}

func TestSpotlight_RunnerErrors(t *testing.T) {
	boom := errors.New("mdfind failed")
	// Substring mode: a failing branch is skipped, not fatal.
	got, _, err := newSpotlight(&fakeRunner{returnErr: boom}).Query(context.Background(), mustParse(t, "x", query.ModeSimple), query.ModeSimple, protocol.SearchRequest{})
	if err != nil || len(got) != 0 {
		t.Errorf("substring: got=%v err=%v want empty, nil", got, err)
	}
	// Regex mode: the error is surfaced.
	_, _, err = newSpotlight(&fakeRunner{returnErr: boom}).Query(context.Background(), mustParse(t, "abc", query.ModeRegex), query.ModeRegex, protocol.SearchRequest{})
	if !errors.Is(err, boom) {
		t.Errorf("regex: err=%v want %v", err, boom)
	}
}

// cappedFake implements CappedRunner so the test can see that the indexer
// prefers it and passes the cap and NUL separator through.
type cappedFake struct {
	fakeRunner
	max int
	sep byte
	n   int
}

func (c *cappedFake) RunCapped(ctx context.Context, max int, sep byte, name string, args ...string) ([]byte, error) {
	c.max, c.sep, c.n = max, sep, c.n+1
	return c.fakeRunner.Run(ctx, name, args...)
}

func TestSpotlight_PrefersCappedRunner(t *testing.T) {
	cf := &cappedFake{}
	if _, _, err := newSpotlight(cf).Query(context.Background(), mustParse(t, "x", query.ModeSimple), query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if cf.n != 1 || cf.max != 500 || cf.sep != 0 {
		t.Errorf("RunCapped n=%d max=%d sep=%d want 1, 500, 0", cf.n, cf.max, cf.sep)
	}
}

// --- ExecRunner.RunCapped ---

func TestExecRunner_RunCapped(t *testing.T) {
	if _, ok := index.LookPath("sh"); !ok {
		t.Skip("sh not available")
	}
	r := index.ExecRunner{}

	// An endless producer is stopped at the cap.
	out, err := r.RunCapped(context.Background(), 3, '\n', "sh", "-c", "while :; do echo line; done")
	if err != nil {
		t.Fatalf("capped: %v", err)
	}
	if string(out) != "line\nline\nline\n" {
		t.Errorf("capped out=%q", out)
	}

	// Below the cap the full output is returned, including an unterminated tail.
	out, err = r.RunCapped(context.Background(), 10, '\n', "sh", "-c", "printf 'a\\nb'")
	if err != nil || string(out) != "a\nb" {
		t.Errorf("short out=%q err=%v", out, err)
	}

	// A failing command below the cap reports its error.
	if _, err := r.RunCapped(context.Background(), 10, '\n', "sh", "-c", "exit 3"); err == nil {
		t.Error("expected an error from a failing command")
	}
}

// --- per-OS backend sets ---

func TestBackendsFor(t *testing.T) {
	ids := func(goos string) string {
		var out []string
		for _, b := range index.BackendsFor(goos, &fakeRunner{}) {
			out = append(out, b.ID())
		}
		return strings.Join(out, ",")
	}
	for goos, want := range map[string]string{
		"darwin":  "spotlight",
		"windows": "everything,wsearch",
		"linux":   "baloo,tracker,plocate",
		"freebsd": "baloo,tracker,plocate",
	} {
		if got := ids(goos); got != want {
			t.Errorf("backendsFor(%s)=%s want %s", goos, got, want)
		}
	}
}

func TestRegistry_SpotlightIsListedAndSelected(t *testing.T) {
	sp := makeIdx("spotlight", "Spotlight", true, protocol.Capabilities{Regex: true})
	reg := index.NewRegistry([]index.Indexer{sp}, "")
	if reg.Default() == nil || reg.Default().ID() != "spotlight" {
		t.Fatalf("Default()=%v want spotlight", reg.Default())
	}
	if infos := reg.Infos(); len(infos) != 1 || infos[0].ID != "spotlight" {
		t.Errorf("Infos()=%+v want spotlight listed", infos)
	}
}

// macOS hands back decomposed names; results must be precomposed so a query
// typed in the browser matches them. (The NFC path is created here because the
// test filesystem, unlike APFS, treats the two forms as different files.)
func TestSpotlight_PathsAreNormalizedToNFC(t *testing.T) {
	dir := t.TempDir()
	nfc := filepath.Join(dir, "r\u00e9sum\u00e9.pdf")
	nfd := filepath.Join(dir, "re\u0301sume\u0301.pdf")
	writeTestFile(t, nfc)

	fr := &fakeRunner{stdouts: []string{nulJoin(nfd)}}
	ast := mustParse(t, "r\u00e9sum\u00e9", query.ModeSimple)
	got, _, err := newSpotlight(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "r\u00e9sum\u00e9.pdf" {
		t.Fatalf("results=%+v want the NFC name", got)
	}
	if !index.Matches(got[0], ast, query.ModeSimple, false) {
		t.Error("an NFC query must match the normalized name")
	}
}

// --- folder pass ---

func TestSpotlight_FolderPassFindsFilesByFolderName(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Tax 2024")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(folder, "receipt.pdf")
	writeTestFile(t, inside)

	fake := &mdfindFake{outputs: map[string]string{
		`|kMDItemFSName == "*tax*"cd`: nulJoin(folder),
		`|kMDItemContentTypeTree == "public.folder" && kMDItemFSName == "*tax*"cd`: nulJoin(folder),
		folder + `|kMDItemFSName == "*"`:                                           nulJoin(inside),
	}}
	ast := mustParse(t, "tax", query.ModeSimple)
	got, _, err := newSpotlight(fake).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range got {
		paths = append(paths, r.Path)
	}
	if strings.Join(paths, ",") != folder+","+inside {
		t.Errorf("paths=%v want the folder and the file inside it", paths)
	}

	// End to end: the pipeline keeps the file as a path-only match, below the folder.
	resp, err := index.Search(context.Background(), newSpotlight(fake), protocol.SearchRequest{Query: "tax", QueryMode: query.ModeSimple, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Total != 2 || resp.Results[0].Path != folder || resp.Results[1].Path != inside {
		t.Errorf("pipeline results=%+v want folder then file", resp.Results)
	}
}

func TestSpotlight_FolderPassSkippedForTitleOnlyAndShortSeeds(t *testing.T) {
	for name, tc := range map[string]struct {
		q   string
		req protocol.SearchRequest
	}{
		"titleOnly":  {"report", nameOnly()},
		"short seed": {"ab", protocol.SearchRequest{}},
	} {
		fake := &mdfindFake{}
		if _, _, err := newSpotlight(fake).Query(context.Background(), mustParse(t, tc.q, query.ModeSimple), query.ModeSimple, tc.req); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 1 {
			t.Errorf("%s: calls=%v want only the name query", name, fake.calls)
		}
	}
}

// --- content pass ---

func TestSpotlight_ContentQueryCompilation(t *testing.T) {
	for q, want := range map[string]string{
		"budget":          `kMDItemTextContent == "budget"cd`,
		"budget 2024":     `(kMDItemTextContent == "budget"cd && kMDItemTextContent == "2024"cd)`,
		"budget -draft":   `(kMDItemTextContent == "budget"cd && kMDItemTextContent != "draft"cd)`,
		`"annual report"`: `kMDItemTextContent == "annual report"cd`,
		`say "hi"`:        `(kMDItemTextContent == "say"cd && kMDItemTextContent == "hi"cd)`,
	} {
		fake := &mdfindFake{}
		req := nameOnly()
		req.Filters.Content = true
		if _, _, err := newSpotlight(fake).Query(context.Background(), mustParse(t, q, query.ModeSimple), query.ModeSimple, req); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 2 || fake.calls[1] != "|"+want {
			t.Errorf("%q: calls=%q want content query %q", q, fake.calls, want)
		}
	}

	// Wildcard mode keeps the user's wildcards in the content query.
	fake := &mdfindFake{}
	req := nameOnly()
	req.Filters.Content = true
	if _, _, err := newSpotlight(fake).Query(context.Background(), mustParse(t, "bud*", query.ModeWildcard), query.ModeWildcard, req); err != nil {
		t.Fatal(err)
	}
	if got := fake.calls[len(fake.calls)-1]; got != `|kMDItemTextContent == "bud*"cd` {
		t.Errorf("wildcard content query=%q", got)
	}
}

func TestSpotlight_ContentOnlyWhenRequested_AndKeptByPipeline(t *testing.T) {
	dir := t.TempDir()
	byName := filepath.Join(dir, "budget.xlsx")
	byContent := filepath.Join(dir, "meeting notes.txt")
	writeTestFile(t, byName)
	writeTestFile(t, byContent)
	fake := &mdfindFake{outputs: map[string]string{
		`|kMDItemFSName == "*budget*"cd`:    nulJoin(byName),
		`|kMDItemTextContent == "budget"cd`: nulJoin(byContent, byName),
	}}

	// Not requested: no content query, no content result.
	resp, err := index.Search(context.Background(), newSpotlight(fake), protocol.SearchRequest{Query: "budget", QueryMode: query.ModeSimple, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Total != 1 {
		t.Fatalf("without content: total=%d want 1", resp.Total)
	}
	for _, c := range fake.calls {
		if strings.Contains(c, "kMDItemTextContent") {
			t.Fatalf("content was queried without being requested: %v", fake.calls)
		}
	}

	req := protocol.SearchRequest{Query: "budget", QueryMode: query.ModeSimple, PageSize: 10}
	req.Filters.Content = true
	resp, err = index.Search(context.Background(), newSpotlight(fake), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Total != 2 {
		t.Fatalf("with content: total=%d want 2", resp.Total)
	}
	if resp.Results[0].Path != byName || resp.Results[0].MatchedContent {
		t.Errorf("first=%+v want the name match, not flagged as a content match", resp.Results[0])
	}
	if resp.Results[1].Path != byContent || !resp.Results[1].MatchedContent {
		t.Errorf("second=%+v want the content match, flagged", resp.Results[1])
	}
}
