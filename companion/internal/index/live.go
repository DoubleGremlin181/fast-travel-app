package index

import (
	"context"
	"sync"
	"time"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
)

// redetectEvery is how stale the set of available backends may get. Probing is
// a handful of PATH lookups, so this only exists to avoid doing them on every
// request.
const redetectEvery = 30 * time.Second

// Live is a Registry that can change while the companion runs: the preferred
// backend can be switched, and backends that appear or disappear (Everything
// installed, plocate removed) are noticed without a restart.
type Live struct {
	mu        sync.Mutex
	runner    Runner
	preferred string
	detect    func(Runner, string) *Registry
	now       func() time.Time
	current   *Registry
	detected  time.Time
}

// NewLive detects the backends once and returns a Live registry.
func NewLive(runner Runner, preferred string) *Live {
	return newLive(runner, preferred, Detect, time.Now)
}

func newLive(runner Runner, preferred string, detect func(Runner, string) *Registry, now func() time.Time) *Live {
	l := &Live{runner: runner, preferred: preferred, detect: detect, now: now}
	l.current = detect(runner, preferred)
	l.detected = now()
	return l
}

// registry returns the current registry, re-detecting when it is stale.
func (l *Live) registry() *Registry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now().Sub(l.detected) >= redetectEvery {
		l.current = l.detect(l.runner, l.preferred)
		l.detected = l.now()
	}
	return l.current
}

// Preferred returns the backend the user asked for, or "" for automatic.
func (l *Live) Preferred() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.preferred
}

// SetPreferred switches the preferred backend ("" = automatic) and re-detects.
// It reports false, changing nothing, when id is not an available backend.
func (l *Live) SetPreferred(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	fresh := l.detect(l.runner, id)
	if id != "" {
		idx, ok := fresh.byID[id]
		if !ok || !idx.Available() {
			return false
		}
	}
	l.preferred = id
	l.current = fresh
	l.detected = l.now()
	return true
}

// Search, Infos and Default delegate to the current registry.
func (l *Live) Search(ctx context.Context, req protocol.SearchRequest) (protocol.SearchResponse, error) {
	return l.registry().Search(ctx, req)
}
func (l *Live) Infos() []protocol.IndexerInfo { return l.registry().Infos() }
func (l *Live) Default() Indexer              { return l.registry().Default() }
