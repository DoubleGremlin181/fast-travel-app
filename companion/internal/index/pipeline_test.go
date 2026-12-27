package index_test

import (
	"context"
	"strings"
	"testing"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// Fixed timestamps in ascending order (milliseconds since epoch).
const (
	ts0 = int64(1000000000000) // ~Sep 2001
	ts1 = int64(1100000000000) // ~Sep 2004
	ts2 = int64(1200000000000) // ~Jan 2008
	ts3 = int64(1300000000000) // ~Mar 2011
)

// testCorpus is a small fixed FileResult set used across pipeline tests.
//
//	a  – "report" prefix in Name, document type, under /docs/, created ts0
//	b  – "report" substring in Name, document type, under /docs/, created ts1
//	c  – "report" only in Path (not Name), document type, unknown createdAt (0)
//	d  – no "report" anywhere, video type
//	e  – "report" prefix in Name, code type, under /code/
//	f1 – "report" substring in Name, other type, ModifiedAt=ts1 (tiebreak pair with f2)
//	f2 – "report" substring in Name, other type, ModifiedAt=ts1 (tiebreak pair with f1)
var testCorpus = []protocol.FileResult{
	{ID: "a", Name: "report_q1.pdf", Path: "/docs/report_q1.pdf", Dir: "/docs", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts0},
	{ID: "b", Name: "annual_report.pdf", Path: "/docs/annual_report.pdf", Dir: "/docs", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts2, CreatedAt: ts1},
	{ID: "c", Name: "summary.txt", Path: "/reports/summary.txt", Dir: "/reports", Ext: "txt", Type: protocol.FileTypeDocument, ModifiedAt: ts3, CreatedAt: 0},
	{ID: "d", Name: "vacation.mp4", Path: "/videos/vacation.mp4", Dir: "/videos", Ext: "mp4", Type: protocol.FileTypeVideo, ModifiedAt: ts0, CreatedAt: ts0},
	{ID: "e", Name: "report_gen.py", Path: "/code/report_gen.py", Dir: "/code", Ext: "py", Type: protocol.FileTypeCode, ModifiedAt: ts2, CreatedAt: ts2},
	{ID: "f1", Name: "b_report.log", Path: "/logs/b_report.log", Dir: "/logs", Ext: "log", Type: protocol.FileTypeOther, ModifiedAt: ts1, CreatedAt: ts1},
	{ID: "f2", Name: "a_report.log", Path: "/logs/a_report.log", Dir: "/logs", Ext: "log", Type: protocol.FileTypeOther, ModifiedAt: ts1, CreatedAt: ts1},
}

// newSearch builds a minimal SearchRequest with sensible defaults.
func newSearch(q string) protocol.SearchRequest {
	return protocol.SearchRequest{
		Query:     q,
		QueryMode: query.ModeSimple,
		Sort:      protocol.Sort{Field: "relevance", Dir: "desc"},
		PageSize:  100,
	}
}

// resultIDs returns the IDs of the results in order, for diagnostic messages.
func resultIDs(results []protocol.FileResult) []string {
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = r.ID
	}
	return out
}

func TestSearch_BasicMatch(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	resp, err := index.Search(context.Background(), idx, newSearch("report"))
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// a, b, c, e, f1, f2 match "report"; d does not.
	if resp.Total != 6 {
		t.Errorf("Total = %d, want 6; results: %v", resp.Total, resultIDs(resp.Results))
	}
	for _, r := range resp.Results {
		if r.ID == "d" {
			t.Error("result 'd' (vacation.mp4) should not match 'report'")
		}
	}
}

func TestSearch_TypeFilter(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := newSearch("report")
	req.Filters.Types = []protocol.FileType{protocol.FileTypeDocument}
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// a, b, c are documents that match "report"; e (code) and f1/f2 (other) are excluded.
	wantIDs := map[string]bool{"a": true, "b": true, "c": true}
	if resp.Total != 3 {
		t.Errorf("Total = %d, want 3; results: %v", resp.Total, resultIDs(resp.Results))
	}
	for _, r := range resp.Results {
		if !wantIDs[r.ID] {
			t.Errorf("unexpected result %q (type=%s) with Types filter=[document]", r.ID, r.Type)
		}
	}
}

func TestSearch_ModifiedRangeFilter(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := newSearch("report")
	req.Filters.ModifiedRange = &protocol.DateRange{From: ts2} // ts2 and ts3 pass; ts1 excluded
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// b(ts2), c(ts3), e(ts2) pass; a(ts1), f1(ts1), f2(ts1) excluded.
	wantIDs := map[string]bool{"b": true, "c": true, "e": true}
	if resp.Total != 3 {
		t.Errorf("Total = %d, want 3; results: %v", resp.Total, resultIDs(resp.Results))
	}
	for _, r := range resp.Results {
		if !wantIDs[r.ID] {
			t.Errorf("unexpected result %q (modifiedAt=%d) with modifiedRange.From=%d", r.ID, r.ModifiedAt, ts2)
		}
	}
}

func TestSearch_CreatedRangeFilter_ExcludesUnknown(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := newSearch("report")
	// From is set, so any result with createdAt==0 (unknown) must be excluded.
	req.Filters.CreatedRange = &protocol.DateRange{From: ts0}
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// c has createdAt=0 → excluded; a(ts0), b(ts1), e(ts2), f1(ts1), f2(ts1) pass.
	if resp.Total != 5 {
		t.Errorf("Total = %d, want 5 (c excluded due to unknown createdAt); results: %v", resp.Total, resultIDs(resp.Results))
	}
	for _, r := range resp.Results {
		if r.ID == "c" {
			t.Error("result 'c' (createdAt=0) should be excluded when a createdRange bound is set")
		}
	}
}

func TestSearch_PathPrefixFilter(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := newSearch("report")
	req.Filters.PathPrefix = "/docs/"
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	// Only a and b are under /docs/.
	wantIDs := map[string]bool{"a": true, "b": true}
	if resp.Total != 2 {
		t.Errorf("Total = %d, want 2; results: %v", resp.Total, resultIDs(resp.Results))
	}
	for _, r := range resp.Results {
		if !wantIDs[r.ID] {
			t.Errorf("unexpected result %q (path=%s) with pathPrefix=/docs/", r.ID, r.Path)
		}
	}
}

func TestSearch_TitleOnly(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})

	// Without TitleOnly: c matches via its path (/reports/summary.txt).
	req := newSearch("report")
	req.Filters.TitleOnly = false
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (TitleOnly=false): %v", err)
	}
	foundC := false
	for _, r := range resp.Results {
		if r.ID == "c" {
			foundC = true
		}
	}
	if !foundC {
		t.Error("TitleOnly=false: expected 'c' (path-only match) to be included")
	}

	// With TitleOnly: c must be excluded because its Name does not contain "report".
	req.Filters.TitleOnly = true
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (TitleOnly=true): %v", err)
	}
	for _, r := range resp.Results {
		if r.ID == "c" {
			t.Error("TitleOnly=true: 'c' (path-only match) should be excluded")
		}
	}
}

func TestSearch_SortModifiedAscDesc(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})

	// Ascending: each successive result must have ModifiedAt >= previous.
	req := newSearch("report")
	req.Sort = protocol.Sort{Field: "modified", Dir: "asc"}
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (modified asc): %v", err)
	}
	prev := int64(0)
	for _, r := range resp.Results {
		if r.ModifiedAt < prev {
			t.Errorf("modified asc: out of order – %q has ModifiedAt=%d after prev=%d", r.ID, r.ModifiedAt, prev)
		}
		prev = r.ModifiedAt
	}

	// Descending: each successive result must have ModifiedAt <= previous.
	req.Sort = protocol.Sort{Field: "modified", Dir: "desc"}
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (modified desc): %v", err)
	}
	prev = int64(1 << 62)
	for _, r := range resp.Results {
		if r.ModifiedAt > prev {
			t.Errorf("modified desc: out of order – %q has ModifiedAt=%d after prev=%d", r.ID, r.ModifiedAt, prev)
		}
		prev = r.ModifiedAt
	}
}

func TestSearch_RelevanceOrder(t *testing.T) {
	// Scoring bucket hierarchy: name-prefix (3) > name-substring (2) > path-only (1).
	// Expected order (desc): e(prefix,ts2) > a(prefix,ts1) > b(substr,ts2) > f2/f1(substr,ts1) > c(path,ts3).
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	resp, err := index.Search(context.Background(), idx, newSearch("report"))
	if err != nil {
		t.Fatalf("Search: %v", err)
	}

	posOf := func(id string) int {
		for i, r := range resp.Results {
			if r.ID == id {
				return i
			}
		}
		return -1
	}
	iA, iB, iC, iE := posOf("a"), posOf("b"), posOf("c"), posOf("e")
	if iA < 0 || iB < 0 || iC < 0 || iE < 0 {
		t.Fatalf("missing results: a=%d b=%d c=%d e=%d; all results: %v", iA, iB, iC, iE, resultIDs(resp.Results))
	}

	// Both prefix matches must rank above the substring match.
	if iA > iB {
		t.Errorf("prefix match 'a' (pos %d) should rank before substring 'b' (pos %d)", iA, iB)
	}
	if iE > iB {
		t.Errorf("prefix match 'e' (pos %d) should rank before substring 'b' (pos %d)", iE, iB)
	}
	// The substring match must rank above the path-only match.
	if iB > iC {
		t.Errorf("substring 'b' (pos %d) should rank before path-only 'c' (pos %d)", iB, iC)
	}
}

func TestSearch_NamePathTiebreak(t *testing.T) {
	// f1 "b_report.log" and f2 "a_report.log" have identical scores:
	// same nameBucket (2), same ModifiedAt (ts1), no history.
	// Deterministic tiebreak by Name ascending: "a_report.log" < "b_report.log" → f2 before f1.
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	resp, err := index.Search(context.Background(), idx, newSearch("report"))
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	iF1, iF2 := -1, -1
	for i, r := range resp.Results {
		switch r.ID {
		case "f1":
			iF1 = i
		case "f2":
			iF2 = i
		}
	}
	if iF1 < 0 || iF2 < 0 {
		t.Fatalf("f1=%d f2=%d: both should be present; results: %v", iF1, iF2, resultIDs(resp.Results))
	}
	if iF2 > iF1 {
		t.Errorf("tiebreak: f2 (Name 'a_report.log', pos %d) should appear before f1 (Name 'b_report.log', pos %d)", iF2, iF1)
	}
}

func TestSearch_HistoryBoost(t *testing.T) {
	// Two results with equal nameBucket (2); h is in History (boost +5), i is not.
	// Score(h) = 20 + 5 + recency(ts1) ≈ 25.055 >> Score(i) = 20 + 0 + recency(ts2) ≈ 20.06.
	// h must rank first.
	items := []protocol.FileResult{
		{ID: "h", Name: "annual_report_h.txt", Path: "/h/annual_report_h.txt", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
		{ID: "i", Name: "annual_report_i.txt", Path: "/i/annual_report_i.txt", Type: protocol.FileTypeDocument, ModifiedAt: ts2, CreatedAt: ts2},
	}
	idx := index.NewMemIndexer(items, protocol.Capabilities{})
	req := newSearch("report")
	req.History = []string{"h"}
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("want 2 results, got %d", len(resp.Results))
	}
	if resp.Results[0].ID != "h" {
		t.Errorf("history boost: 'h' should rank first; got %q first (results: %v)", resp.Results[0].ID, resultIDs(resp.Results))
	}
}

func TestSearch_Pagination(t *testing.T) {
	// 6 items match "report". PageSize=2 → 3 pages.
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := newSearch("report")
	req.PageSize = 2

	// Page 0: 2 results, Total=6.
	req.Page = 0
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search page 0: %v", err)
	}
	if resp.Total != 6 {
		t.Errorf("page 0: Total = %d, want 6", resp.Total)
	}
	if len(resp.Results) != 2 {
		t.Errorf("page 0: len(Results) = %d, want 2", len(resp.Results))
	}
	if resp.Page != 0 {
		t.Errorf("page 0: Page = %d, want 0", resp.Page)
	}

	// Page 1: next 2 results, Total still 6.
	req.Page = 1
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search page 1: %v", err)
	}
	if resp.Total != 6 {
		t.Errorf("page 1: Total = %d, want 6", resp.Total)
	}
	if len(resp.Results) != 2 {
		t.Errorf("page 1: len(Results) = %d, want 2", len(resp.Results))
	}
	if resp.Page != 1 {
		t.Errorf("page 1: Page = %d, want 1", resp.Page)
	}

	// Page 0 and page 1 must return different results.
	page0IDs := resultIDs(resp.Results)
	req.Page = 0
	resp0, _ := index.Search(context.Background(), idx, req)
	req.Page = 1
	resp1, _ := index.Search(context.Background(), idx, req)
	for _, id0 := range resultIDs(resp0.Results) {
		for _, id1 := range resultIDs(resp1.Results) {
			if id0 == id1 {
				t.Errorf("page 0 and page 1 share result %q (page0=%v page1=%v)", id0, resultIDs(resp0.Results), page0IDs)
			}
		}
	}

	// Out-of-range page → empty results, Total still 6.
	req.Page = 100
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search page 100: %v", err)
	}
	if resp.Total != 6 {
		t.Errorf("page 100: Total = %d, want 6", resp.Total)
	}
	if len(resp.Results) != 0 {
		t.Errorf("page 100: len(Results) = %d, want 0", len(resp.Results))
	}
}

func TestSearch_DegradedFlag(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	idx.DegradedVal = true
	resp, err := index.Search(context.Background(), idx, newSearch("report"))
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !resp.Degraded {
		t.Error("Degraded should be true when MemIndexer.DegradedVal is true")
	}
}

func TestSearch_NonNilEmptyResults(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	// This query matches nothing in the corpus.
	resp, err := index.Search(context.Background(), idx, newSearch("zzz_no_match_ever_zzz"))
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if resp.Results == nil {
		t.Error("Results must be a non-nil empty slice (not nil) when nothing matches")
	}
	if len(resp.Results) != 0 {
		t.Errorf("Results should be empty, got %d results", len(resp.Results))
	}
	if resp.Total != 0 {
		t.Errorf("Total = %d, want 0", resp.Total)
	}
}

// financeCorpus is a small fixture used by path-scope and regex-broadening tests.
//
//	g1 – "Finance" in path dir only; name is neutral
//	g2 – "Finance" in name only; path dir is neutral (name appears in path but dir doesn't contain Finance)
//	g3 – "Finance" in both name and path
//	g4 – "Finance" nowhere
//
// NOTE: In g2, the Path field is set to a directory that does not contain the
// word "Finance", so Path="/accounting/budget.xlsx" while Name="Finance_plan.xlsx".
// This lets us distinguish name-only vs path-only matches cleanly.
var financeCorpus = []protocol.FileResult{
	{ID: "g1", Name: "quarterly.pdf", Path: "/Finance/quarterly.pdf", Dir: "/Finance", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
	{ID: "g2", Name: "Finance_plan.xlsx", Path: "/accounting/budget.xlsx", Dir: "/accounting", Ext: "xlsx", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
	{ID: "g3", Name: "Finance_summary.pdf", Path: "/Finance/Finance_summary.pdf", Dir: "/Finance", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
	{ID: "g4", Name: "budget.csv", Path: "/other/budget.csv", Dir: "/other", Ext: "csv", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
}

// TestSearch_ExplicitPathScope verifies that an explicit path:-scoped term is
// never broadened to also check the name field (TitleOnly=false), and that
// TitleOnly=true coerces the path: leaf to a name check instead.
func TestSearch_ExplicitPathScope(t *testing.T) {
	idx := index.NewMemIndexer(financeCorpus, protocol.Capabilities{})

	// TitleOnly=false: explicit path:Finance leaf stays path-scoped (broadenToPath
	// only widens name-field leaves). So only files with "Finance" in their PATH
	// match; a file with "Finance" only in its name does NOT match.
	req := newSearch("path:Finance")
	req.Filters.TitleOnly = false
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (path:Finance, TitleOnly=false): %v", err)
	}
	// g1 and g3 have Finance in their path → must match.
	// g2 has Finance only in its name, not path → must NOT match.
	// g4 has Finance nowhere → must NOT match.
	foundG1, foundG3 := false, false
	for _, r := range resp.Results {
		switch r.ID {
		case "g1":
			foundG1 = true
		case "g2":
			t.Error("TitleOnly=false: g2 (Finance only in name, path lacks it) must NOT match explicit path:Finance — path: leaf must not be broadened to name")
		case "g3":
			foundG3 = true
		case "g4":
			t.Error("TitleOnly=false: g4 (Finance nowhere) must NOT match")
		}
	}
	if !foundG1 {
		t.Error("TitleOnly=false: g1 (Finance in path dir, not in name) must match explicit path:Finance")
	}
	if !foundG3 {
		t.Error("TitleOnly=false: g3 (Finance in both name and path) must match explicit path:Finance")
	}

	// TitleOnly=true: coerceFieldsToName forces the path: leaf to evaluate
	// against the name field. Outcome: g2 (Finance in name) and g3 (Finance in
	// both) now match; g1 (Finance only in path dir, not in name) no longer does.
	req.Filters.TitleOnly = true
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (path:Finance, TitleOnly=true): %v", err)
	}
	foundG2, foundG3 := false, false
	for _, r := range resp.Results {
		switch r.ID {
		case "g1":
			t.Error("TitleOnly=true: g1 (Finance only in path, not name) must NOT match once path: is coerced to name-check")
		case "g2":
			foundG2 = true
		case "g3":
			foundG3 = true
		case "g4":
			t.Error("TitleOnly=true: g4 (Finance nowhere) must NOT match")
		}
	}
	if !foundG2 {
		t.Error("TitleOnly=true: g2 (Finance in name) must match — path: leaf coerced to name-check")
	}
	if !foundG3 {
		t.Error("TitleOnly=true: g3 (Finance in both name and path) must match")
	}
}

// TestSearch_RegexPathBroadening verifies that a regex-mode query without an
// explicit path: prefix is broadened to name-OR-path (TitleOnly=false), so a
// file whose PATH matches the pattern is included even when the name does not.
func TestSearch_RegexPathBroadening(t *testing.T) {
	idx := index.NewMemIndexer(financeCorpus, protocol.Capabilities{})

	// "Finance" in regex mode produces a regex leaf with field="name".
	// broadenToPath then wraps it as OR(name-regex, path-regex), so g1
	// (Finance in path dir, not in name) is returned.
	req := newSearch("Finance")
	req.QueryMode = query.ModeRegex
	req.Filters.TitleOnly = false
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (regex Finance, TitleOnly=false): %v", err)
	}
	// g1 matches via path, g2 via name, g3 via both; g4 matches neither.
	foundG1 := false
	for _, r := range resp.Results {
		switch r.ID {
		case "g1":
			foundG1 = true
		case "g4":
			t.Error("regex TitleOnly=false: g4 (Finance nowhere) must NOT match")
		}
	}
	if !foundG1 {
		t.Error("regex TitleOnly=false: g1 (Finance in path only) must match — regex leaves are broadened to name-OR-path")
	}
	if resp.Total != 3 {
		t.Errorf("regex TitleOnly=false: want 3 results (g1, g2, g3), got %d: %v", resp.Total, resultIDs(resp.Results))
	}
}

// TestSearch_ExactPhrase verifies the ExactPhrase option: a 2-word query
// matches both results as AND'd terms (default), but only the file whose
// name contains the exact contiguous phrase when ExactPhrase=true.
func TestSearch_ExactPhrase(t *testing.T) {
	// p1: both words present but joined with underscore (not a space).
	// p2: both words present as a contiguous phrase with a space.
	phraseCorpus := []protocol.FileResult{
		{ID: "p1", Name: "annual_report.pdf", Path: "/docs/annual_report.pdf", Dir: "/docs", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
		{ID: "p2", Name: "annual report.pdf", Path: "/docs/annual report.pdf", Dir: "/docs", Ext: "pdf", Type: protocol.FileTypeDocument, ModifiedAt: ts1, CreatedAt: ts1},
	}
	idx := index.NewMemIndexer(phraseCorpus, protocol.Capabilities{})

	// ExactPhrase=false (default): "annual report" is AND'd; both p1 and p2 match.
	req := newSearch("annual report")
	req.ExactPhrase = false
	resp, err := index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (ExactPhrase=false): %v", err)
	}
	if resp.Total != 2 {
		t.Errorf("ExactPhrase=false: want 2 results (AND match), got %d: %v", resp.Total, resultIDs(resp.Results))
	}

	// ExactPhrase=true: the whole query is one ordered phrase; only p2 matches
	// ("annual report" is a contiguous substring of its name; p1 has an underscore).
	req.ExactPhrase = true
	resp, err = index.Search(context.Background(), idx, req)
	if err != nil {
		t.Fatalf("Search (ExactPhrase=true): %v", err)
	}
	if resp.Total != 1 {
		t.Errorf("ExactPhrase=true: want 1 result (phrase match only), got %d: %v", resp.Total, resultIDs(resp.Results))
	}
	if resp.Total == 1 && resp.Results[0].ID != "p2" {
		t.Errorf("ExactPhrase=true: want p2 (phrase match), got %q", resp.Results[0].ID)
	}
}

func TestSearch_EmptyQueryError(t *testing.T) {
	idx := index.NewMemIndexer(testCorpus, protocol.Capabilities{})
	req := protocol.SearchRequest{
		Query:    "",
		PageSize: 10,
	}
	_, err := index.Search(context.Background(), idx, req)
	if err == nil {
		t.Error("Search with an empty query should return an error")
	}
}

// Files inside hidden or dependency folders rank below ordinary name matches,
// unless the query itself asks for a dot-name.
func TestSearch_NoisePathsRankBelowDocuments(t *testing.T) {
	items := []protocol.FileResult{
		{ID: "/home/u/.cache/app/report.bin", Name: "report.bin", Path: "/home/u/.cache/app/report.bin", ModifiedAt: 9e12},
		{ID: "/home/u/proj/node_modules/x/report.js", Name: "report.js", Path: "/home/u/proj/node_modules/x/report.js", ModifiedAt: 9e12},
		{ID: "/home/u/Documents/Annual Report.pdf", Name: "Annual Report.pdf", Path: "/home/u/Documents/Annual Report.pdf", ModifiedAt: 1e12},
	}
	resp, err := index.Search(context.Background(), index.NewMemIndexer(items, protocol.Capabilities{}), protocol.SearchRequest{Query: "report", QueryMode: query.ModeSimple})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("results=%d want 3 (noise is ranked down, not removed)", len(resp.Results))
	}
	if resp.Results[0].Name != "Annual Report.pdf" {
		t.Errorf("top=%q want the document, not a cache/dependency file", resp.Results[0].Name)
	}

	// A dot-query is a request for hidden files: no penalty.
	hidden := []protocol.FileResult{
		{ID: "/home/u/.bashrc", Name: ".bashrc", Path: "/home/u/.bashrc"},
		{ID: "/home/u/notes/my.bashrc.txt", Name: "my.bashrc.txt", Path: "/home/u/notes/my.bashrc.txt"},
	}
	resp, err = index.Search(context.Background(), index.NewMemIndexer(hidden, protocol.Capabilities{}), protocol.SearchRequest{Query: ".bashrc", QueryMode: query.ModeSimple})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Results[0].Name != ".bashrc" {
		t.Errorf("top=%q want .bashrc", resp.Results[0].Name)
	}
}

// The user's own files outrank system files even when the system file has the
// stronger name match.
func TestSearch_HomeFilesOutrankSystemFiles(t *testing.T) {
	defer index.SetHomeDir("/home/u/")()
	items := []protocol.FileResult{
		{ID: "/usr/share/terminfo/r/report+da2", Name: "report+da2", Path: "/usr/share/terminfo/r/report+da2"},
		{ID: "/home/u/Documents/Quarterly Report.pdf", Name: "Quarterly Report.pdf", Path: "/home/u/Documents/Quarterly Report.pdf"},
		{ID: "/home/u/.cache/report.tmp", Name: "report.tmp", Path: "/home/u/.cache/report.tmp"},
	}
	resp, err := index.Search(context.Background(), index.NewMemIndexer(items, protocol.Capabilities{}), protocol.SearchRequest{Query: "report", QueryMode: query.ModeSimple})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range resp.Results {
		order = append(order, r.Name)
	}
	want := "Quarterly Report.pdf,report+da2,report.tmp"
	if got := strings.Join(order, ","); got != want {
		t.Errorf("order=%s want %s", got, want)
	}
}
