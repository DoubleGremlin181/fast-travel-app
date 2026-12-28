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

// --- shared test helpers ---

type runCall struct {
	name string
	args []string
}

// fakeRunner records calls and returns pre-canned stdout strings in order.
// Once the stdouts slice is exhausted, the last element is repeated.
// An empty stdouts slice always returns nil output.
// If returnErr is non-nil it is returned from every Run call (no output).
type fakeRunner struct {
	calls     []runCall
	stdouts   []string
	returnErr error
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runCall{name: name, args: args})
	if f.returnErr != nil {
		return nil, f.returnErr
	}
	if len(f.stdouts) == 0 {
		return nil, nil
	}
	idx := len(f.calls) - 1
	if idx >= len(f.stdouts) {
		idx = len(f.stdouts) - 1
	}
	return []byte(f.stdouts[idx]), nil
}

// writeTestFile creates a file at path with dummy content.
func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("testcontent"), 0o644); err != nil {
		t.Fatalf("create test file %s: %v", path, err)
	}
}

// argsContain reports whether val appears anywhere in args.
func argsContain(args []string, val string) bool {
	for _, a := range args {
		if a == val {
			return true
		}
	}
	return false
}

// argIndex returns the first position of val in args, or -1 if not found.
func argIndex(args []string, val string) int {
	for i, a := range args {
		if a == val {
			return i
		}
	}
	return -1
}

// --- PlocateIndexer tests ---

func TestPlocate_Capabilities(t *testing.T) {
	idx := index.NewPlocateIndexer(&fakeRunner{})
	caps := idx.Capabilities()
	if caps.BooleanOps {
		t.Error("BooleanOps should be false")
	}
	if !caps.PrefixWildcard {
		t.Error("PrefixWildcard should be true")
	}
	if !caps.InfixWildcard {
		t.Error("InfixWildcard should be true")
	}
	if !caps.Regex {
		t.Error("Regex should be true")
	}
	if !caps.PathScope {
		t.Error("PathScope should be true")
	}
	if caps.Content {
		t.Error("Content should be false")
	}
}

func TestPlocate_IDAndName(t *testing.T) {
	idx := index.NewPlocateIndexer(&fakeRunner{})
	if idx.ID() != "plocate" {
		t.Errorf("ID=%q want plocate", idx.ID())
	}
	if idx.Name() != "plocate" {
		t.Errorf("Name=%q want plocate", idx.Name())
	}
}

func TestPlocate_RegexMode_Command(t *testing.T) {
	// inv.*\.pdf → longest required literal run is ".pdf" (4); seed not the raw pattern.
	dir := t.TempDir()
	f := filepath.Join(dir, "invoice.pdf")
	writeTestFile(t, f)

	fr := &fakeRunner{stdouts: []string{f + "\n"}}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate" // set explicitly so the assertion is deterministic in CI

	ast, _ := query.Parse(`inv.*\.pdf`, query.ModeRegex)
	results, degraded, err := idx.Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !degraded {
		t.Error("expected degraded=true for regex mode (candidate set + post-filter)")
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}

	if len(fr.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(fr.calls))
	}
	call := fr.calls[0]

	if call.name != "plocate" {
		t.Errorf("binary: got %q, want plocate", call.name)
	}
	if argsContain(call.args, "--regexp") {
		t.Error("regex mode must NOT use --regexp (RE2 vs BRE incompatibility)")
	}
	if !argsContain(call.args, "-i") {
		t.Error("expected -i (case-insensitive) flag")
	}
	if !argsContain(call.args, "500") {
		t.Error("expected limit 500")
	}
	ddIdx := argIndex(call.args, "--")
	if ddIdx < 0 {
		t.Fatal("expected -- in args")
	}
	// Seed must come after -- and must NOT be the raw RE2 pattern.
	lastArg := call.args[len(call.args)-1]
	if lastArg == `inv.*\.pdf` {
		t.Errorf("raw RE2 pattern passed to plocate (BRE incompatible): %q", lastArg)
	}
	if argIndex(call.args, lastArg) <= ddIdx {
		t.Error("seed must appear after --")
	}
}

func TestPlocate_SubstringMode_Command(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "report.pdf")
	writeTestFile(t, f)

	fr := &fakeRunner{stdouts: []string{f + "\n"}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("report", query.ModeSimple)
	results, degraded, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if degraded {
		t.Error("expected degraded=false")
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}

	if len(fr.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(fr.calls))
	}
	call := fr.calls[0]

	if argsContain(call.args, "--regexp") {
		t.Error("--regexp must NOT appear in substring mode")
	}
	if !argsContain(call.args, "-i") {
		t.Error("expected -i flag")
	}
	if !argsContain(call.args, "500") {
		t.Error("expected limit 500")
	}
	if !argsContain(call.args, "report") {
		t.Error("expected seed 'report' in args")
	}
	ddIdx := argIndex(call.args, "--")
	seedIdx := argIndex(call.args, "report")
	if ddIdx < 0 {
		t.Fatal("expected -- in args")
	}
	if ddIdx >= seedIdx {
		t.Error("-- must appear before the seed")
	}
}

func TestPlocate_ORQuery_TwoInvocations(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "alpha.txt")
	f2 := filepath.Join(dir, "beta.txt")
	writeTestFile(t, f1)
	writeTestFile(t, f2)

	fr := &fakeRunner{stdouts: []string{f1 + "\n", f2 + "\n"}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("alpha | beta", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}

	if len(fr.calls) != 2 {
		t.Fatalf("expected 2 runner calls (one per OR branch), got %d", len(fr.calls))
	}
	// Seeds should be "alpha" and "beta" in some order.
	seed0 := fr.calls[0].args[len(fr.calls[0].args)-1]
	seed1 := fr.calls[1].args[len(fr.calls[1].args)-1]
	if (seed0 != "alpha" || seed1 != "beta") && (seed0 != "beta" || seed1 != "alpha") {
		t.Errorf("unexpected seeds %q, %q; want alpha and beta", seed0, seed1)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results (union of branches), got %d", len(results))
	}
}

func TestPlocate_MissingPathsSkipped(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	writeTestFile(t, real)

	stale := "/nonexistent/path/stale_entry_12345.txt"
	fr := &fakeRunner{stdouts: []string{real + "\n" + stale + "\n"}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("real", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result (stale skipped), got %d", len(results))
	}
	if results[0].Path != real {
		t.Errorf("path=%q want %q", results[0].Path, real)
	}
}

func TestPlocate_DeduplicatePaths(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "shared.txt")
	writeTestFile(t, f)

	// Both OR branches return the same path.
	fr := &fakeRunner{stdouts: []string{f + "\n", f + "\n"}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("shared | shared", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 deduplicated result, got %d", len(results))
	}
}

func TestPlocate_PureNegation_NoRunnerCall(t *testing.T) {
	fr := &fakeRunner{}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("-foo", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(fr.calls) != 0 {
		t.Errorf("expected no runner calls for pure-negation branch, got %d", len(fr.calls))
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results, got %d", len(results))
	}
}

func TestPlocate_BlankLinesIgnored(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "note.txt")
	writeTestFile(t, f)

	// stdout with leading/trailing blank lines and whitespace-only line.
	stdout := "\n  \n" + f + "\n\n"
	fr := &fakeRunner{stdouts: []string{stdout}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("note", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
}

func TestPlocate_ResultsNeverNil(t *testing.T) {
	fr := &fakeRunner{stdouts: []string{""}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse("anything", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if results == nil {
		t.Error("results must never be nil")
	}
}

func TestPlocate_RegexMode_BroadFallback(t *testing.T) {
	// ^.*$ has no required literal ≥ 2 chars → broad → "/" whole-index scan.
	dir := t.TempDir()
	f := filepath.Join(dir, "anything.txt")
	writeTestFile(t, f)

	fr := &fakeRunner{stdouts: []string{f + "\n"}}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"

	ast, _ := query.Parse(`^.*$`, query.ModeRegex)
	_, degraded, err := idx.Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !degraded {
		t.Error("expected degraded=true for broad regex fallback")
	}
	if len(fr.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(fr.calls))
	}
	call := fr.calls[0]
	lastArg := call.args[len(call.args)-1]
	if lastArg != "/" {
		t.Errorf("broad fallback must query '/', got %q", lastArg)
	}
	if argsContain(call.args, "--regexp") {
		t.Error("broad fallback must NOT use --regexp")
	}
}

func TestPlocate_RegexMode_AlternationSeeds(t *testing.T) {
	// foo|bar → two seeds → two substring queries, results unioned.
	dir := t.TempDir()
	f1 := filepath.Join(dir, "foo.txt")
	f2 := filepath.Join(dir, "bar.txt")
	writeTestFile(t, f1)
	writeTestFile(t, f2)

	fr := &fakeRunner{stdouts: []string{f1 + "\n", f2 + "\n"}}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"

	ast, _ := query.Parse(`foo|bar`, query.ModeRegex)
	results, degraded, err := idx.Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !degraded {
		t.Error("expected degraded=true for regex alternation mode")
	}
	if len(fr.calls) != 2 {
		t.Fatalf("expected 2 runner calls (one per alternation seed), got %d", len(fr.calls))
	}
	seed0 := fr.calls[0].args[len(fr.calls[0].args)-1]
	seed1 := fr.calls[1].args[len(fr.calls[1].args)-1]
	if (seed0 != "foo" || seed1 != "bar") && (seed0 != "bar" || seed1 != "foo") {
		t.Errorf("expected seeds foo and bar, got %q and %q", seed0, seed1)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results (union of branches), got %d", len(results))
	}
}

func TestPlocate_RegexMode_DegradedTrue(t *testing.T) {
	// Any regex query returns degraded=true regardless of seed extraction.
	dir := t.TempDir()
	f := filepath.Join(dir, "report.pdf")
	writeTestFile(t, f)

	fr := &fakeRunner{stdouts: []string{f + "\n"}}
	idx := index.NewPlocateIndexer(fr)

	ast, _ := query.Parse(`report`, query.ModeRegex)
	_, degraded, err := idx.Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !degraded {
		t.Error("expected degraded=true for all regex mode queries")
	}
}

func TestPlocate_RunnerError_RegexMode(t *testing.T) {
	// locate exits non-zero when nothing matches, so a failing lookup is "no
	// results", not a failed search — a regex typed letter by letter would
	// otherwise keep erroring.
	fr := &fakeRunner{returnErr: errors.New("exit status 1")}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"

	ast, _ := query.Parse(`report`, query.ModeRegex)
	got, degraded, err := idx.Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{})
	if err != nil || len(got) != 0 || !degraded {
		t.Errorf("got=%v degraded=%v err=%v want empty, degraded, nil", got, degraded, err)
	}
}

func TestPlocate_RunnerError_SubstringMode(t *testing.T) {
	// Runner errors in substring mode are silently skipped (branch skipped → empty results).
	fr := &fakeRunner{returnErr: errors.New("plocate: database not found")}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"

	ast, _ := query.Parse("report", query.ModeSimple)
	results, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Errorf("substring mode swallows runner errors; got unexpected error: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("expected 0 results when runner errors; got %d", len(results))
	}
}

// TestPlocate_CapHit_Degraded verifies Bug C: when plocate returns exactly the
// candidate cap (500 lines), degraded is set to true because the result set may
// be incomplete. Paths are non-existent on disk (stale entries silently skipped
// by Normalize), but degraded must still be true.
func TestPlocate_CapHit_Degraded(t *testing.T) {
	// Build a stdout with exactly 500 non-existent path lines.
	var sb strings.Builder
	for i := range 500 {
		fmt.Fprintf(&sb, "/nonexistent/cap_test/file%04d.txt\n", i)
	}

	fr := &fakeRunner{stdouts: []string{sb.String()}}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"

	ast, _ := query.Parse("file", query.ModeSimple)
	_, degraded, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !degraded {
		t.Error("expected degraded=true when backend returns exactly the candidate cap (500 paths)")
	}
}

// --- home-first pass and glob-safe patterns ---

func TestPlocate_HomePassRunsFirstWithLargerCap(t *testing.T) {
	dir := t.TempDir()
	inHome := filepath.Join(dir, "home-report.txt")
	elsewhere := filepath.Join(dir, "sys-report.txt")
	writeTestFile(t, inHome)
	writeTestFile(t, elsewhere)

	fr := &fakeRunner{stdouts: []string{inHome + "\n", elsewhere + "\n" + inHome + "\n"}}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"
	idx.Home = "/home/me/"

	ast, _ := query.Parse("report", query.ModeSimple)
	got, degraded, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if degraded {
		t.Error("degraded should be false below both caps")
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls=%d want 2 (home pass, then whole disk)", len(fr.calls))
	}
	if got, want := strings.Join(fr.calls[0].args, " "), "-i -A -l 2000 -- report /home/me/"; got != want {
		t.Errorf("home pass args=%q want %q", got, want)
	}
	if got, want := strings.Join(fr.calls[1].args, " "), "-i -l 500 -- report"; got != want {
		t.Errorf("whole-disk args=%q want %q", got, want)
	}
	if len(got) != 2 || got[0].Path != inHome {
		t.Errorf("results=%v want home hit first, duplicates removed", got)
	}
}

func TestPlocate_NoHomeMeansSingleLookup(t *testing.T) {
	fr := &fakeRunner{}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"
	ast, _ := query.Parse("report", query.ModeSimple)
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 1 {
		t.Errorf("calls=%d want 1", len(fr.calls))
	}
}

func TestPlocate_GlobMetacharactersAreMatchedLiterally(t *testing.T) {
	fr := &fakeRunner{}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"
	// A bare "[draft]" would be read by locate as a whole-path glob.
	ast := query.Node{Op: "phrase", Field: "name", Value: "[draft]"}
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if got := fr.calls[0].args[len(fr.calls[0].args)-1]; got != `*\[draft]*` {
		t.Errorf("pattern=%q want %q", got, `*\[draft]*`)
	}
}

func TestPlocate_MultiWordQueryRequiresEveryWordInTheIndex(t *testing.T) {
	fr := &fakeRunner{}
	idx := index.NewPlocateIndexer(fr)
	idx.Bin = "plocate"
	req := protocol.SearchRequest{}
	req.Filters.PathPrefix = "/home/me/Documents"
	ast, _ := query.Parse("commonword zebra -draft", query.ModeSimple)
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, req); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 1 {
		t.Fatalf("calls=%d want 1", len(fr.calls))
	}
	// Both positive words and the path filter are ANDed; the negated word is not sent.
	if got, want := strings.Join(fr.calls[0].args, " "), "-i -A -l 500 -- commonword zebra /home/me/Documents"; got != want {
		t.Errorf("args=%q want %q", got, want)
	}
}
