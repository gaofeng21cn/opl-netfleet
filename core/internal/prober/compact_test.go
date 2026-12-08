package prober

import (
	"fmt"
	"testing"
	"time"
)

func TestHealthTableCompactMemoryEvictsStalePolicyAndCapsEntries(t *testing.T) {
	ht := NewHealthTable()
	now := time.Unix(1700000000, 0)

	ht.Put(Sample{Node: Node{UID: "keep-1", ProviderID: "p1", Name: "SG-1"}, State: Available, DelayMS: 25, At: now})
	ht.Put(Sample{Node: Node{UID: "drop-dead", ProviderID: "p2", Name: "Dead-1"}, State: Available, DelayMS: 45, At: now})

	// Stale policy SHA entry for valid node -> must be evicted.
	ht.PutQualification(QualificationKey{
		PolicySHA: "old-sha",
		ServiceID: "openai:ai-openai",
		NodeUID:   "keep-1",
	}, QualificationResult{State: Passed, At: now})

	// Active policy SHA entries exceeding maxEntries=3 -> oldest must be evicted first.
	for i := 0; i < 6; i++ {
		svc := fmt.Sprintf("svc-%d", i)
		at := now.Add(time.Duration(i) * time.Minute)
		ht.PutQualification(QualificationKey{
			PolicySHA: "active-sha",
			ServiceID: svc,
			NodeUID:   "keep-1",
		}, QualificationResult{State: Passed, At: at})
		ht.PutProbeResult("keep-1", svc, QualificationResult{State: Passed, At: at})
	}

	stats := ht.CompactMemory(map[string]bool{"keep-1": true}, "active-sha", 3)
	if stats.EvictedNodes != 1 || stats.RemainingNodes != 1 {
		t.Fatalf("unexpected node compaction stats: %+v", stats)
	}
	if stats.RemainingQuals != 3 {
		t.Fatalf("expected 3 newest active-sha qualifications retained, got %+v", stats)
	}
	if _, ok := ht.GetQualification(QualificationKey{PolicySHA: "old-sha", ServiceID: "openai:ai-openai", NodeUID: "keep-1"}); ok {
		t.Fatalf("stale policy qualification entry survived compaction")
	}
	if _, ok := ht.GetQualification(QualificationKey{PolicySHA: "active-sha", ServiceID: "svc-0", NodeUID: "keep-1"}); ok {
		t.Fatalf("oldest active qualification entry svc-0 should have been evicted")
	}
	for _, kept := range []string{"svc-3", "svc-4", "svc-5"} {
		if _, ok := ht.GetQualification(QualificationKey{PolicySHA: "active-sha", ServiceID: kept, NodeUID: "keep-1"}); !ok {
			t.Fatalf("newest active qualification entry %s was unexpectedly evicted", kept)
		}
		if _, ok := ht.GetProbeResult("keep-1", kept); !ok {
			t.Fatalf("newest probe result %s was unexpectedly evicted", kept)
		}
	}
}
