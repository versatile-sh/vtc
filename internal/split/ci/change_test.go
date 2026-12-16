package ci_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

func TestBuildEstimatesANewUnitFromItsSiblingsThenTheMedianOfItsKind(t *testing.T) {
	in := ci.Input{Task: "test", Identity: identity, Shards: 3, CutTests: true,
		Packages: []string{"m/big", "m/new", "m/old", "m/other"},
		Declared: decl(map[string][]string{
			"m/big":   {"TestA", "TestB", "TestC", "TestNew"},
			"m/new":   {"TestN"},
			"m/old":   {"TestO"},
			"m/other": {"TestX", "TestY"},
		}),
		Times: times(t, map[string]int64{"m/big TestA": 400, "m/big TestB": 600, "m/big TestC": 800, "m/old": 50, "m/old TestO": 50,
			"m/other": 70, "m/other TestX": 30, "m/other TestY": 30})}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/big"}) {
		t.Fatalf("cut %v, want [m/big]", p.Cut)
	}
	if got := p.EstimatesMS["m/big TestNew"]; got != 600 {
		t.Fatalf("a new test in a cut package is estimated at %d, want 600, the median of its package's tests", got)
	}
	if got := p.EstimatesMS["m/new"]; got != 50 {
		t.Fatalf("a new package is estimated at %d, want 50, the lower median of the timed packages", got)
	}
	if !slices.Equal(p.Unknown, []string{"m/big TestNew", "m/new"}) {
		t.Fatalf("unknown %v", p.Unknown)
	}

	other := in.Declared["m/other"]
	other.Tests = append(other.Tests, "TestZ")
	in.Declared["m/other"] = other
	p, err = ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.EstimatesMS["m/other"]; got != 100 {
		t.Fatalf("a whole package with a new test is estimated at %d, want 100: 70 timed plus 30 for the new test", got)
	}
}

func TestShardTimesMarksEveryPlannedUnitSeenAndRecordsTheOverhead(t *testing.T) {
	in := input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 2)
	in.Times.Plans = 6
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Generation != 7 {
		t.Fatalf("generation %d, want 7", p.Generation)
	}
	i := shardOf(p, "m/slow")
	s, err := ci.ReadStream([]byte(`{"Action":"pass","Package":"m/slow","Elapsed":0.9}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(5000, 0)
	f, err := s.ShardTimes(p, i, at, false, 1500*time.Millisecond, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"m/slow", "m/mid", "m/a", "m/b", "m/c"} {
		if f.Units[u].Seen != 7 {
			t.Fatalf("unit %s seen at %d, want 7", u, f.Units[u].Seen)
		}
	}
	perPackage := (1500 - 900) / int64(len(p.Shards[i].Units))
	if len(f.Overhead) != 1 || f.Overhead[0].Milliseconds != perPackage {
		t.Fatalf("overhead %v, want one sample of %dms", f.Overhead, perPackage)
	}
}

func TestCheckCountsAnIdenticalRetriedRecordOnce(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 3))
	if err != nil {
		t.Fatal(err)
	}
	rs := records(p, "id")
	v := ci.Check(p, "id", append(rs, rs[2]))
	if !v.OK() || !slices.Equal(v.Retried, []int{2}) || !slices.Equal(v.Kept, []int{0, 1, 2}) {
		t.Fatalf("an identical re-upload: %+v", v)
	}
}

type simUnit struct {
	id string
	ms int64
}

func simStream(units []simUnit) []byte {
	var b bytes.Buffer
	for _, u := range units {
		fmt.Fprintf(&b, `{"Action":"pass","Package":%q,"Elapsed":%g}`+"\n", u.id, float64(u.ms)/1000)
	}
	return b.Bytes()
}

func TestPlansRebalanceAsDurationsShiftAndAreDeterministic(t *testing.T) {
	const shards, units, overheadMS = 4, 80, 250
	rng := rand.New(rand.NewPCG(7, 11))
	truth := map[string]int64{}
	var pkgs []string
	for i := range units {
		id := fmt.Sprintf("m/p%02d", i)
		pkgs = append(pkgs, id)
		truth[id] = 100 + rng.Int64N(900)
	}
	shift := map[int]func(i int, ms int64) int64{
		2: func(i int, ms int64) int64 {
			if i >= 60 {
				return ms * 2
			}
			return ms
		},
		3: func(i int, ms int64) int64 {
			switch {
			case i < 4:
				return ms * 5
			case i < 8:
				return ms / 5
			}
			return ms
		},
	}
	settled := map[int]string{4: "one run after a 5x shift and two runs after a 2x drift", 5: "with steady durations"}
	dir := t.TempDir()
	store := filepath.Join(dir, "times.json")
	var merged timing.File
	for run := 1; run <= 5; run++ {
		if f, ok := shift[run]; ok {
			for i, id := range pkgs {
				truth[id] = f(i, truth[id])
			}
		}
		in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Times: merged, Shards: shards}
		p, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		shuffled := slices.Clone(pkgs)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		in.Packages = shuffled
		again, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := p.Bytes()
		b, _ := again.Bytes()
		if !bytes.Equal(a, b) {
			t.Fatalf("run %d: the same inputs in another order gave another plan", run)
		}

		var realMax, realTotal int64
		paths := []string{}
		if run > 1 {
			paths = append(paths, store)
		}
		for i, s := range p.Shards {
			var ran []simUnit
			var spent int64
			for _, u := range s.Units {
				ran = append(ran, simUnit{u, truth[u]})
				spent += truth[u]
			}
			wall := spent + overheadMS*int64(len(s.Units))
			realMax, realTotal = max(realMax, wall), realTotal+wall
			stream, err := ci.ReadStream(simStream(ran))
			if err != nil {
				t.Fatal(err)
			}
			f, err := stream.ShardTimes(p, i, time.Unix(int64(10000+run), 0), false, time.Duration(wall)*time.Millisecond, nil, ci.Host{})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, fmt.Sprintf("r%d-s%d.json", run, i))
			if err := timing.Write(path, f); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, path)
		}
		realRatio := float64(realMax) / (float64(realTotal) / shards)
		if merged, err = timing.Merge(paths...); err != nil {
			t.Fatal(err)
		}
		merged.Prune(0)
		if err := timing.Write(store, merged); err != nil {
			t.Fatal(err)
		}
		predRatio := 0.0
		if p.IdealMS > 0 {
			predRatio = float64(p.PredictedMS) / float64(p.IdealMS)
		}
		t.Logf("run %d: predicted max/ideal %.3f, real max/ideal %.3f, overhead %dms", run, predRatio, realRatio, p.OverheadMS)
		if run == 1 {
			if !p.Even {
				t.Fatal("the first plan has no timings and must say so")
			}
			continue
		}
		if predRatio > 1.10 {
			t.Fatalf("run %d: predicted max/ideal %.3f > 1.10", run, predRatio)
		}
		if why, ok := settled[run]; ok && realRatio > 1.10 {
			t.Fatalf("run %d: real max/ideal %.3f > 1.10 %s", run, realRatio, why)
		}
		if run > 2 && p.OverheadMS != overheadMS {
			t.Fatalf("run %d: learned overhead %dms, want %d", run, p.OverheadMS, overheadMS)
		}
	}
	if len(merged.Units) != units {
		t.Fatalf("the store holds %d units, want %d", len(merged.Units), units)
	}
}
