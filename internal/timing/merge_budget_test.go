package timing_test

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/timing"
)

type mergeCost struct {
	units   int
	mallocs uint64
	bytes   uint64
}

func writeMergeInputs(tb testing.TB, dir string, units int) (in, part, out string) {
	tb.Helper()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	big := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest", Keep: 5, Units: map[string]timing.Unit{}, Plans: 5}
	for i := range units {
		samples := make([]timing.Sample, 0, 5)
		for s := range 5 {
			samples = append(samples, timing.Sample{Milliseconds: int64(100 + i%997 + s), At: t0.Add(time.Duration(s) * time.Hour), Pass: true, Gen: s + 1})
		}
		big.Units[fmt.Sprintf("example.com/m/p%03d TestUnit%05d", i/500, i)] = timing.Unit{Samples: samples, Seen: 5}
	}
	shard := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest", Keep: 5, Units: map[string]timing.Unit{}, Plans: 6}
	for i := range min(500, units) {
		shard.Units[fmt.Sprintf("example.com/m/p000 TestUnit%05d", i)] = timing.Unit{Samples: []timing.Sample{{Milliseconds: 50, At: t0.Add(6 * time.Hour), Pass: true, Gen: 6}}, Seen: 6}
	}
	in, part, out = filepath.Join(dir, "times.json"), filepath.Join(dir, "shard.json"), filepath.Join(dir, "merged.json")
	for path, f := range map[string]timing.File{in: big, part: shard} {
		if err := timing.Write(path, f); err != nil {
			tb.Fatal(err)
		}
	}
	return in, part, out
}

func measureMerge(tb testing.TB, units int) mergeCost {
	tb.Helper()
	in, part, out := writeMergeInputs(tb, tb.TempDir(), units)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	merged, err := timing.Merge(in, part)
	if err == nil {
		err = timing.Write(out, merged)
	}
	runtime.ReadMemStats(&after)
	if err != nil {
		tb.Fatal(err)
	}
	if len(merged.Units) != units {
		tb.Fatalf("merged %d units, want %d", len(merged.Units), units)
	}
	return mergeCost{units: units, mallocs: after.Mallocs - before.Mallocs, bytes: after.TotalAlloc - before.TotalAlloc}
}

func TestMergeOf50000UnitsAllocatesLinearlyWithinBudget(t *testing.T) {
	small, large := measureMerge(t, 5000), measureMerge(t, 50000)
	t.Logf("5000 units: %d mallocs, %d bytes; 50000 units: %d mallocs, %d bytes", small.mallocs, small.bytes, large.mallocs, large.bytes)
	if limit := uint64(1_100_000); large.mallocs > limit {
		t.Fatalf("merging 50,000 units made %d allocations, the budget is %d", large.mallocs, limit)
	}
	if limit := uint64(180 << 20); large.bytes > limit {
		t.Fatalf("merging 50,000 units allocated %d bytes, the budget is %d", large.bytes, limit)
	}
	if large.mallocs > 12*small.mallocs || large.bytes > 12*small.bytes {
		t.Fatalf("10x the units cost %.1fx the allocations and %.1fx the bytes, want at most 12x", float64(large.mallocs)/float64(small.mallocs), float64(large.bytes)/float64(small.bytes))
	}
}

func BenchmarkMerge50000(b *testing.B) {
	in, part, out := writeMergeInputs(b, b.TempDir(), 50000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		merged, err := timing.Merge(in, part)
		if err == nil {
			err = timing.Write(out, merged)
		}
		if err != nil {
			b.Fatal(err)
		}
	}
}
