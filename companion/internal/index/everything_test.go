package index_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// --- EverythingIndexer tests ---

const esBase = "-full-path-and-name -match-path -cp 65001 -n 2000"

func newEverything(fr index.Runner) *index.EverythingIndexer {
	idx := index.NewEverythingIndexer(fr)
	idx.Bin = "es"
	return idx
}

func TestEverything_IdentityAndCapabilities(t *testing.T) {
	idx := newEverything(&fakeRunner{})
	if idx.ID() != "everything" || idx.Name() != "Everything" {
		t.Errorf("ID=%q Name=%q", idx.ID(), idx.Name())
	}
	want := protocol.Capabilities{BooleanOps: true, PrefixWildcard: true, InfixWildcard: true, Regex: true, PathScope: true, Content: false}
	if got := idx.Capabilities(); got != want {
		t.Errorf("Capabilities=%+v", got)
	}
}

func TestEverything_RegexPatternFollowsMinusR(t *testing.T) {
	// es -r takes the NEXT argument as the regex, so nothing may sit between them.
	fr := &fakeRunner{}
	ast, _ := query.Parse(`invoice-\d{4}`, query.ModeRegex)
	if _, _, err := newEverything(fr).Query(context.Background(), ast, query.ModeRegex, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(fr.calls[0].args, " "), esBase+` -r invoice-\d{4}`; got != want {
		t.Errorf("args=%q want %q", got, want)
	}
}

func TestEverything_SubstringSendsEveryLiteralAsATerm(t *testing.T) {
	fr := &fakeRunner{}
	ast, _ := query.Parse(`commonword zebra -draft`, query.ModeSimple)
	if _, _, err := newEverything(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 1 {
		t.Fatalf("calls=%d want 1", len(fr.calls))
	}
	if got, want := strings.Join(fr.calls[0].args, " "), esBase+" commonword zebra"; got != want {
		t.Errorf("args=%q want %q", got, want)
	}
}

func TestEverything_LiteralsCannotBecomeSwitchesOrOperators(t *testing.T) {
	fr := &fakeRunner{}
	// A phrase holding Everything operators and a leading dash.
	ast := query.Node{Op: "phrase", Field: "name", Value: `-exit !secret a|b size:big "q"`}
	if _, _, err := newEverything(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	terms := fr.calls[0].args[len(strings.Fields(esBase)):]
	if got, want := strings.Join(terms, ","), "exit,secret,a,b,size,big,q"; got != want {
		t.Errorf("terms=%q want %q", got, want)
	}
	for _, term := range terms {
		if strings.HasPrefix(term, "-") || strings.HasPrefix(term, "/") || strings.ContainsAny(term, `|!<>:"`) {
			t.Errorf("unsafe term %q", term)
		}
	}
}

func TestEverything_HomePassRunsFirst(t *testing.T) {
	fr := &fakeRunner{}
	idx := newEverything(fr)
	idx.Home = `C:\Users\me`
	ast, _ := query.Parse("report", query.ModeSimple)
	if _, _, err := idx.Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(fr.calls) != 2 {
		t.Fatalf("calls=%d want 2", len(fr.calls))
	}
	if got, want := strings.Join(fr.calls[0].args, " "), esBase+` -path C:\Users\me report`; got != want {
		t.Errorf("home pass=%q want %q", got, want)
	}
	if got, want := strings.Join(fr.calls[1].args, " "), esBase+" report"; got != want {
		t.Errorf("whole-disk pass=%q want %q", got, want)
	}
}

func TestEverything_ORBranchesNegationStaleAndDuplicates(t *testing.T) {
	dir := t.TempDir()
	hit := filepath.Join(dir, "report.txt")
	writeTestFile(t, hit)

	fr := &fakeRunner{stdouts: []string{hit + "\r\n\r\n" + filepath.Join(dir, "gone.txt") + "\r\n" + hit + "\r\n"}}
	ast, _ := query.Parse("alpha OR beta", query.ModeSimple)
	got, degraded, err := newEverything(fr).Query(context.Background(), ast, query.ModeSimple, protocol.SearchRequest{})
	if err != nil || degraded {
		t.Fatalf("err=%v degraded=%v", err, degraded)
	}
	if len(fr.calls) != 2 {
		t.Errorf("calls=%d want one per OR branch", len(fr.calls))
	}
	if len(got) != 1 || got[0].Path != hit {
		t.Errorf("results=%+v want the one existing file once", got)
	}

	fr2 := &fakeRunner{}
	neg := query.Node{Op: "not", Node: &query.Node{Op: "term", Field: "name", Value: "x"}}
	res, _, err := newEverything(fr2).Query(context.Background(), neg, query.ModeSimple, protocol.SearchRequest{})
	if err != nil || res == nil || len(res) != 0 || len(fr2.calls) != 0 {
		t.Errorf("pure negation: res=%v calls=%d err=%v", res, len(fr2.calls), err)
	}
}
