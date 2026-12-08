package timing_test

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/timing"
)

func TestMergeOf50000UnitsStaysUnderOneSecondAnd100MB(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	big := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest", Keep: 5, Units: map[string]timing.Unit{}}
	for i := range 50000 {
		var samples []timing.Sample
		for s := range 5 {
			samples = append(samples, timing.Sample{Milliseconds: int64(100 + i%997 + s), At: t0.Add(time.Duration(s) * time.Hour), Pass: true, Gen: s + 1})
		}
		big.Units[fmt.Sprintf("example.com/m/p%03d TestUnit%05d", i/500, i)] = timing.Unit{Samples: samples, Seen: 5}
	}
	big.Plans = 5
	shard := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest", Keep: 5, Units: map[string]timing.Unit{}, Plans: 6}
	for i := range 500 {
		shard.Units[fmt.Sprintf("example.com/m/p000 TestUnit%05d", i)] = timing.Unit{Samples: []timing.Sample{{Milliseconds: 50, At: t0.Add(6 * time.Hour), Pass: true, Gen: 6}}, Seen: 6}
	}
	in, part, out := filepath.Join(dir, "times.json"), filepath.Join(dir, "shard.json"), filepath.Join(dir, "merged.json")
	for path, f := range map[string]timing.File{in: big, part: shard} {
		if err := timing.Write(path, f); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	done := make(chan struct{})
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
				runtime.ReadMemStats(&m)
				if m.HeapInuse > peak.Load() {
					peak.Store(m.HeapInuse)
				}
			}
		}
	}()
	start := time.Now()
	merged, err := timing.Merge(in, part)
	if err == nil {
		err = timing.Write(out, merged)
	}
	d := time.Since(start)
	close(done)
	if err != nil {
		t.Fatal(err)
	}
	mb := (peak.Load() - min(peak.Load(), base.HeapInuse)) >> 20
	t.Logf("merged %d units in %v, peak heap %d MB above the start", len(merged.Units), d, mb)
	if d > raceSlowdown*time.Second || mb > 100 {
		t.Fatalf("merging 50,000 units took %v and %d MB, the budget is %v and 100 MB", d, mb, raceSlowdown*time.Second)
	}
}
