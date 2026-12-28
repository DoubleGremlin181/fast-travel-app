package index_test

import (
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// --- WindowsSearchIndexer tests ---

func newWSearch(fr index.Runner) *index.WindowsSearchIndexer {
	idx := index.NewWindowsSearchIndexer(fr)
	idx.Bin = "powershell"
	return idx
}

// script returns the PowerShell source of call i.
func script(t *testing.T, fr *fakeRunner, i int) string {
	t.Helper()
	args := fr.calls[i].args
	if len(args) != 4 || args[0] != "-NoProfile" || args[1] != "-NonInteractive" || args[2] != "-Command" {
		t.Fatalf("args=%v", args)
	}
	return args[3]
}

var charCodes = regexp.MustCompile(`\$q=\(-join \[char\[\]\]\(([0-9,]+)\)\);`)

// decodeSeed recovers the text the script assigns to $q.
func decodeSeed(t *testing.T, src string) string {
	t.Helper()
	m := charCodes.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("no char-code seed in script: %s", src)
	}
	var units []uint16
	for _, n := range strings.Split(m[1], ",") {
		v, _ := strconv.Atoi(n)
		units = append(units, uint16(v))
	}
	return string(utf16.Decode(units))
}

func TestWSearch_IdentityAndCapabilities(t *testing.T) {
	idx := newWSearch(&fakeRunner{})
	if idx.ID() != "wsearch" || idx.Name() != "Windows Search" {
		t.Errorf("ID=%q Name=%q", idx.ID(), idx.Name())
	}
	want := protocol.Capabilities{BooleanOps: true, PrefixWildcard: true, InfixWildcard: true, Regex: true, PathScope: true, Content: true}
	if got := idx.Capabilities(); got != want {
		t.Errorf("Capabilities=%+v", got)
	}
}

func TestWSearch_QueryTextNeverAppearsAsScript(t *testing.T) {
	// Each of these would break out of a quoted PowerShell string if the text
	// were interpolated: PowerShell treats ‘ ’ ‚ ‛ as quote characters too.
	for _, seed := range []string{
		"x’; Start-Process calc; ‘",
		"a'; calc; '",
		"$(calc)",
		"`calc`",
		`"; calc; "`,
		"John’s notes",
		"日本語 🎉",
	} {
		fr := &fakeRunner{}
		ast := query.Node{Op: "phrase", Field: "name", Value: seed}
		if _, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
			t.Fatal(err)
		}
		src := script(t, fr, 0)
		if got := decodeSeed(t, src); got != seed {
			t.Errorf("seed round-trip: got %q want %q", got, seed)
		}
		// Apart from the numeric char codes, the script is the same for every seed.
		fixed := charCodes.ReplaceAllString(src, "$$q=SEED;")
		for _, bad := range []string{"calc", "’", "‘", "John", "日本語"} {
			if strings.Contains(fixed, bad) {
				t.Errorf("seed %q leaked into the script as text (%q found)", seed, bad)
			}
		}
	}
}

func TestWSearch_ScriptShape(t *testing.T) {
	fr := &fakeRunner{}
	ast, _ := query.Parse("report", query.ModeSimple)
	if _, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	src := script(t, fr, 0)
	for _, want := range []string{
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8",
		"SELECT TOP 500 System.ItemUrl, System.ItemPathDisplay FROM SystemIndex",
		"SCOPE='file:'",
		"System.FileName LIKE '%$l%'",
		"ORDER BY System.DateModified DESC",
		`.Replace('[','[[]').Replace('%','[%]').Replace('_','[_]').Replace("'","''")`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("script missing %q:\n%s", want, src)
		}
	}
}

func TestWSearch_RowsUseTheRealPathAndFallBackToDisplayPath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "bericht.txt")
	writeTestFile(t, real)
	// Row 1: the URL is the real location, the display path is localised and
	// does not exist. Row 2: only the display path resolves.
	other := filepath.Join(dir, "second.txt")
	writeTestFile(t, other)
	out := "file:" + real + "\t" + filepath.Join(dir, "Benutzer", "bericht.txt") + "\r\n" +
		"file:" + filepath.Join(dir, "nope", "second.txt") + "\t" + other + "\r\n"

	fr := &fakeRunner{stdouts: []string{out}}
	ast, _ := query.Parse("x", query.ModeSimple)
	got, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range got {
		paths = append(paths, r.Path)
	}
	if strings.Join(paths, ",") != real+","+other {
		t.Errorf("paths=%v want %v", paths, []string{real, other})
	}
}

func TestWSearch_PathScopedTermsAreNotUsedAsNameSeed(t *testing.T) {
	fr := &fakeRunner{}
	ast, _ := query.Parse("path:projects report", query.ModeSimple)
	if _, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := decodeSeed(t, script(t, fr, 0)); got != "report" {
		t.Errorf("seed=%q want report (\"projects\" is longer but need not be in the file name)", got)
	}
}

func TestWSearch_RegexIsServedFromLiteralSeeds(t *testing.T) {
	fr := &fakeRunner{}
	ast, _ := query.Parse(`invoice-\d{4}`, query.ModeRegex)
	_, degraded, err := newWSearch(fr).Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil || !degraded {
		t.Fatalf("err=%v degraded=%v want nil, true", err, degraded)
	}
	if len(fr.calls) != 1 || decodeSeed(t, script(t, fr, 0)) != "invoice-" {
		t.Errorf("want one name query seeded with the literal run")
	}

	// No usable literal: nothing to ask the index.
	fr2 := &fakeRunner{}
	ast, _ = query.Parse(`^\d+$`, query.ModeRegex)
	got, degraded, err := newWSearch(fr2).Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil || !degraded || got == nil || len(got) != 0 || len(fr2.calls) != 0 {
		t.Errorf("broad regex: got=%v degraded=%v calls=%d err=%v", got, degraded, len(fr2.calls), err)
	}
}

func TestWSearch_ContentQueryOnlyWhenRequested(t *testing.T) {
	dir := t.TempDir()
	byName := filepath.Join(dir, "budget.xlsx")
	byContent := filepath.Join(dir, "notes.txt")
	writeTestFile(t, byName)
	writeTestFile(t, byContent)

	fr := &fakeRunner{stdouts: []string{byName + "\n", byContent + "\n" + byName + "\n"}}
	req := protocol.SearchRequest{}
	req.Filters.Content = true
	ast, _ := query.Parse("budget", query.ModeSimple)
	got, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 2 || !strings.Contains(script(t, fr, 1), `CONTAINS('""$l""')`) {
		t.Fatalf("want a name query then a CONTAINS query, got %d calls", len(fr.calls))
	}
	if len(got) != 2 || got[0].MatchedContent || !got[1].MatchedContent || got[1].Path != byContent {
		t.Errorf("results=%+v want name hit unflagged, content hit flagged", got)
	}

	fr2 := &fakeRunner{}
	if _, _, err := newWSearch(fr2).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr2.calls) != 1 {
		t.Errorf("content must not be queried unless requested (calls=%d)", len(fr2.calls))
	}
}

func TestWSearch_ORBranchesAndPureNegation(t *testing.T) {
	fr := &fakeRunner{}
	ast, _ := query.Parse("alpha OR beta", query.ModeSimple)
	if _, _, err := newWSearch(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 2 {
		t.Errorf("calls=%d want one per OR branch", len(fr.calls))
	}
	fr2 := &fakeRunner{}
	neg := query.Node{Op: "not", Node: &query.Node{Op: "term", Field: "name", Value: "x"}}
	got, _, err := newWSearch(fr2).Query(context.Background(), neg, query.ModeSimple, protocol.SearchRequest{})
	if err != nil || got == nil || len(fr2.calls) != 0 {
		t.Errorf("pure negation: got=%v calls=%d err=%v", got, len(fr2.calls), err)
	}
}
