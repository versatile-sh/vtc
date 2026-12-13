package playwright_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestBuildPacksWorkerLanesSoEachShardsWorkersFinishTogether(t *testing.T) {
	files := []struct {
		name  string
		tests int
		each  time.Duration
	}{
		{"a.spec.ts", 10, 700 * time.Millisecond}, {"b.spec.ts", 8, 850 * time.Millisecond}, {"c.spec.ts", 6, 500 * time.Millisecond},
		{"d.spec.ts", 12, 600 * time.Millisecond}, {"e.spec.ts", 9, time.Second}, {"f.spec.ts", 5, 800 * time.Millisecond},
		{"g.spec.ts", 7, 900 * time.Millisecond}, {"h.spec.ts", 4, 750 * time.Millisecond}, {"i.spec.ts", 11, 500 * time.Millisecond},
		{"j.spec.ts", 6, time.Second}, {"k.spec.ts", 3, 600 * time.Millisecond}, {"l.spec.ts", 8, 400 * time.Millisecond},
	}
	var l playwright.Listing
	times := playwright.Times{}
	var total time.Duration
	for _, f := range files {
		for n := range f.tests {
			id, err := playwright.ID("chromium", f.name, n+1, fmt.Sprintf("case %d", n))
			if err != nil {
				t.Fatal(err)
			}
			l.Tests = append(l.Tests, playwright.Test{ID: id, Project: "chromium", File: f.name, Line: n + 1, Title: fmt.Sprintf("case %d", n)})
			times[id] = f.each
			total += f.each
		}
	}
	const shards, workers = 4, 2
	in := buildInput(l, times, shards)
	in.Workers = workers
	p, err := playwright.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Method != playwright.MethodLanes {
		t.Fatalf("method %q, want %q", p.Method, playwright.MethodLanes)
	}
	limit := total/(shards*workers) + 1500*time.Millisecond
	seen := 0
	for _, s := range p.Shards {
		seen += len(s.IDs)
		if len(s.Lanes) != workers || s.Cost != slices.Max(s.Lanes) {
			t.Fatalf("shard %d lanes %v cost %v", s.Index, s.Lanes, s.Cost)
		}
		if slices.Max(s.Lanes) > limit {
			t.Fatalf("shard %d lanes %v: the slowest lane is over %v", s.Index, s.Lanes, limit)
		}
	}
	if seen != len(l.Tests) {
		t.Fatalf("%d tests planned, want %d", seen, len(l.Tests))
	}
	in.Workers = 0
	sums, err := playwright.Build(in)
	if err != nil || sums.Method == playwright.MethodLanes || sums.Shards[0].Lanes != nil {
		t.Fatalf("one worker kept the sum partition: %q %v", sums.Method, err)
	}
}
