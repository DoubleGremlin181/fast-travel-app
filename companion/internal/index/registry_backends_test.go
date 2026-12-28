package index_test

import (
	"context"
	"testing"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/index"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/query"
)

// --- Registry wiring tests for Windows backends ---

var (
	capsWSearch = protocol.Capabilities{
		BooleanOps: true, PrefixWildcard: true, InfixWildcard: true,
		Regex: false, PathScope: true, Content: true,
	}
	capsEverything = protocol.Capabilities{
		BooleanOps: true, PrefixWildcard: true, InfixWildcard: true,
		Regex: true, PathScope: true, Content: false,
	}
)

func TestRegistry_WindowsBackends_InInfos(t *testing.T) {
	// Both backends must appear in Infos() in priority order:
	// everything (index 3) before wsearch (index 4) in priorityOrder.
	everything := makeIdx("everything", "Everything", false, capsEverything)
	wsearch := makeIdx("wsearch", "Windows Search", false, capsWSearch)

	reg := index.NewRegistry([]index.Indexer{wsearch, everything}, "")
	infos := reg.Infos()

	if len(infos) != 2 {
		t.Fatalf("Infos() len=%d want 2", len(infos))
	}
	if infos[0].ID != "everything" {
		t.Errorf("infos[0].ID=%q want everything (higher priority)", infos[0].ID)
	}
	if infos[1].ID != "wsearch" {
		t.Errorf("infos[1].ID=%q want wsearch", infos[1].ID)
	}
	if !infos[0].Capabilities.Regex {
		t.Error("everything.Capabilities.Regex should be true")
	}
	if infos[1].Capabilities.Regex {
		t.Error("wsearch.Capabilities.Regex should be false")
	}
	if !infos[1].Capabilities.Content {
		t.Error("wsearch.Capabilities.Content should be true")
	}
	if infos[0].Capabilities.Content {
		t.Error("everything.Capabilities.Content should be false")
	}
}

func TestRegistry_RegexRouting_ToEverything(t *testing.T) {
	// On Windows with Everything available, regex queries route to Everything
	// (regex-capable) and degraded=false.
	everything := makeIdx("everything", "Everything", true, capsEverything)
	wsearch := makeIdx("wsearch", "Windows Search", true, capsWSearch)

	reg := index.NewRegistry([]index.Indexer{wsearch, everything}, "")
	if reg.Default() == nil {
		t.Fatal("Default() must not be nil")
	}
	if reg.Default().ID() != "everything" {
		t.Errorf("Default()=%q want everything (higher priority, available)", reg.Default().ID())
	}

	resp, err := reg.Search(context.Background(), protocol.SearchRequest{
		Query: "report", QueryMode: query.ModeRegex, PageSize: 10,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if resp.Indexer != "everything" {
		t.Errorf("resp.Indexer=%q want everything (native regex routing)", resp.Indexer)
	}
	if resp.Degraded {
		t.Error("resp.Degraded must be false when Everything is available for regex")
	}
}

func TestRegistry_WindowsSearch_NoRegexCapable_FallsBackDegraded(t *testing.T) {
	// If only WSearch is available (no regex-capable backend), a regex request
	// falls back to the default and Degraded=true.
	wsearch := makeIdx("wsearch", "Windows Search", true, capsWSearch)

	reg := index.NewRegistry([]index.Indexer{wsearch}, "")
	resp, err := reg.Search(context.Background(), protocol.SearchRequest{
		Query: "report", QueryMode: query.ModeRegex, PageSize: 10,
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if resp.Indexer != "wsearch" {
		t.Errorf("resp.Indexer=%q want wsearch (only available backend)", resp.Indexer)
	}
	if !resp.Degraded {
		t.Error("resp.Degraded must be true when no regex-capable backend is available")
	}
}
