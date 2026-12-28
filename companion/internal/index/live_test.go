package index

import (
	"testing"
	"time"

	"github.com/DoubleGremlin181/fast-travel-app/companion/internal/protocol"
)

func TestLive_SwitchPreferredAndNoticeNewBackends(t *testing.T) {
	plocate := NewMemIndexer(nil, protocol.Capabilities{})
	plocate.IDVal, plocate.NameVal = "plocate", "plocate"
	baloo := NewMemIndexer(nil, protocol.Capabilities{})
	baloo.IDVal, baloo.NameVal, baloo.AvailableVal = "baloo", "KDE Baloo", false

	clock := time.Unix(1_700_000_000, 0)
	detections := 0
	live := newLive(nil, "", func(_ Runner, preferred string) *Registry {
		detections++
		return NewRegistry([]Indexer{baloo, plocate}, preferred)
	}, func() time.Time { return clock })

	if got := live.Default().ID(); got != "plocate" {
		t.Fatalf("default=%q want plocate (baloo is unavailable)", got)
	}
	if live.SetPreferred("baloo") {
		t.Error("an unavailable backend must not be selectable")
	}
	if live.SetPreferred("nope") || live.Preferred() != "" {
		t.Error("an unknown backend must not be selectable")
	}

	// Baloo gets installed while the companion runs.
	baloo.AvailableVal = true
	before := detections
	live.Infos()
	if detections != before {
		t.Error("backends should not be re-probed on every call")
	}
	clock = clock.Add(31 * time.Second)
	if got := live.Default().ID(); got != "baloo" {
		t.Errorf("after re-detection default=%q want baloo (higher priority, now available)", got)
	}

	if !live.SetPreferred("plocate") || live.Preferred() != "plocate" || live.Default().ID() != "plocate" {
		t.Errorf("explicit choice not applied: preferred=%q default=%q", live.Preferred(), live.Default().ID())
	}
	if !live.SetPreferred("") || live.Default().ID() != "baloo" {
		t.Errorf("back to automatic: default=%q want baloo", live.Default().ID())
	}
}
