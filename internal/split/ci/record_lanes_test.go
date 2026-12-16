package ci_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func mustStream(t *testing.T, lines ...string) ci.Stream {
	t.Helper()
	s, err := ci.ReadStream([]byte(strings.Join(lines, "\n") + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestReadStreamCollapsesAPackageReportedBySeveralProcesses(t *testing.T) {
	t.Run("pass then fail", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"pass","Package":"m/x","Elapsed":0.25}`,
			`{"Action":"fail","Package":"m/x","Elapsed":0.125}`,
		)
		if !slices.Equal(s.Packages, []ci.Result{{Name: "m/x", Result: "fail"}}) || !slices.Equal(s.Failed, []string{"m/x"}) {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
		run := s.Timing(ci.Plan{Shards: []ci.Shard{{Units: []string{"m/x"}}}}, 0, time.Unix(1, 0), false)
		want := (time.Duration(0.25*float64(time.Second)) + time.Duration(0.125*float64(time.Second))).Milliseconds()
		if len(run.Units) != 1 || run.Units[0].Milliseconds != want {
			t.Fatalf("package time %v, want %dms summed across both processes", run.Units, want)
		}
	})
	t.Run("pass then skip", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"pass","Package":"m/x","Elapsed":0.25}`,
			`{"Action":"skip","Package":"m/x","Elapsed":0.25}`,
		)
		if !slices.Equal(s.Packages, []ci.Result{{Name: "m/x", Result: "pass"}}) || s.Failed != nil {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
	})
	t.Run("skip then pass", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"skip","Package":"m/x","Elapsed":0.25}`,
			`{"Action":"pass","Package":"m/x","Elapsed":0.25}`,
		)
		if !slices.Equal(s.Packages, []ci.Result{{Name: "m/x", Result: "pass"}}) || s.Failed != nil {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
	})
	t.Run("skip then skip", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"skip","Package":"m/x","Elapsed":0.25}`,
			`{"Action":"skip","Package":"m/x","Elapsed":0.25}`,
		)
		if !slices.Equal(s.Packages, []ci.Result{{Name: "m/x", Result: "skip"}}) || s.Failed != nil {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
	})
	t.Run("build-failed beats fail", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"fail","Package":"m/x","Elapsed":0.25}`,
			`{"Action":"fail","Package":"m/x","FailedBuild":"m/x","Elapsed":0.125}`,
		)
		if !slices.Equal(s.Packages, []ci.Result{{Name: "m/x", Result: "build-failed"}}) || !slices.Equal(s.Failed, []string{"m/x"}) {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
	})
	t.Run("first seen order", func(t *testing.T) {
		s := mustStream(t,
			`{"Action":"pass","Package":"m/b","Elapsed":0.25}`,
			`{"Action":"pass","Package":"m/a","Elapsed":0.25}`,
			`{"Action":"fail","Package":"m/b","Elapsed":0.25}`,
			`{"Action":"skip","Package":"m/c","Elapsed":0.25}`,
		)
		want := []ci.Result{{Name: "m/b", Result: "fail"}, {Name: "m/a", Result: "pass"}, {Name: "m/c", Result: "skip"}}
		if !slices.Equal(s.Packages, want) || !slices.Equal(s.Failed, []string{"m/b"}) {
			t.Fatalf("packages %v failed %v", s.Packages, s.Failed)
		}
	})
}

func TestShardTimesSamplesOverheadPerLane(t *testing.T) {
	s := mustStream(t,
		`{"Action":"pass","Package":"m/a","Elapsed":0.5}`,
		`{"Action":"pass","Package":"m/b","Elapsed":0.25}`,
		`{"Action":"pass","Package":"m/x","Test":"TestA","Elapsed":0.25}`,
		`{"Action":"pass","Package":"m/x","Test":"TestB","Elapsed":0.125}`,
		`{"Action":"pass","Package":"m/x","Elapsed":0.875}`,
	)
	at := time.Unix(50, 0)
	wall := 1000 * time.Millisecond
	whole := ci.Plan{Task: "test", Generation: 4, Shards: []ci.Shard{{Units: []string{"m/a", "m/b"}}}}
	none, err := s.ShardTimes(whole, 0, at, false, wall, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	one, err := s.ShardTimes(whole, 0, at, false, wall, []ci.LaneRun{{Units: whole.Shards[0].Units, WallMS: wall.Milliseconds()}}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(none.Overhead) != 1 || none.Overhead[0].Milliseconds != 125 || one.Overhead[0].Milliseconds != none.Overhead[0].Milliseconds {
		t.Fatalf("one lane %v, none %v, want 125ms both: (1000-500-250)/2", one.Overhead, none.Overhead)
	}
	two, err := s.ShardTimes(whole, 0, at, false, wall, []ci.LaneRun{
		{Units: []string{"m/a"}, WallMS: 800},
		{Units: []string{"m/b"}, WallMS: 400},
	}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(two.Overhead) != 1 || two.Overhead[0].Milliseconds != 225 {
		t.Fatalf("two lanes %v, want 225ms: (800-500 + 400-250)/2", two.Overhead)
	}
	cut := ci.Plan{Task: "test", Generation: 4, Shards: []ci.Shard{{Units: []string{"m/x TestA", "m/x TestB"}}}}
	split, err := s.ShardTimes(cut, 0, at, true, wall, []ci.LaneRun{{Units: []string{"m/x TestA", "m/x TestB"}, WallMS: 800}}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(split.Overhead) != 1 || split.Overhead[0].Milliseconds != 425 {
		t.Fatalf("split package %v, want 425ms from test times 250+125, not the package's 875", split.Overhead)
	}
	across, err := s.ShardTimes(cut, 0, at, true, wall, []ci.LaneRun{
		{Units: []string{"m/x TestA"}, WallMS: 500},
		{Units: []string{"m/x TestB"}, WallMS: 200},
	}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(across.Overhead) != 1 || across.Overhead[0].Milliseconds != 162 {
		t.Fatalf("one package in two lanes %v, want 162ms: (500-250 + 200-125)/2", across.Overhead)
	}
}
