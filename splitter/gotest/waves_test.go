package gotest_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

type spawns struct {
	fakeRunner
	mu  sync.Mutex
	got []string
}

func (s *spawns) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	s.mu.Lock()
	s.got = append(s.got, name+" "+strings.Join(args, " "))
	s.mu.Unlock()
	return s.fakeRunner.Run(ctx, dir, name, args...)
}

func (s *spawns) count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.got {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func wavesRequest(jobs int) port.SplitRequest {
	times := map[string]time.Duration{"m/a": 10 * time.Second, "m/b": 40 * time.Second, "m/c": 20 * time.Second, "m/d": 30 * time.Second}
	return port.SplitRequest{Step: step(port.Split{Shards: 4}), Root: "/repo", Times: times, Fallback: jobs, OneMachine: true}
}

func warmCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"00", "40", "80", "c0"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, name+"aa-a"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestShardsOnOneMachineRunAsOneGoTestLongestFirst(t *testing.T) {
	cache := warmCache(t)
	for _, jobs := range []int{2, 4, 8} {
		r := &spawns{fakeRunner: runner()}
		req := wavesRequest(jobs)
		req.GoCache = cache
		p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{`go test -json -race -count=1 -timeout 75m m/b m/d m/c m/e m/a > "$SHINSOKU_RESULTS"`}
		if got := commands(p); !slices.Equal(got, want) {
			t.Fatalf("jobs %d: commands =\n%s\nwant one go test with go own default -p (no -p flag), longest first, m/e at the median:\n%s", jobs, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if n := r.count("go test "); n != 0 {
			t.Fatalf("jobs %d: %d go test spawns while planning, want 0: %q", jobs, n, r.got)
		}
	}
}

func TestShardsOnOneMachineWithAColdBuildCacheRunWithPerShardParallelism(t *testing.T) {
	for _, cache := range []string{"", filepath.Join(t.TempDir(), "none"), t.TempDir()} {
		req := wavesRequest(4)
		req.GoCache = cache
		p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{fmt.Sprintf(`go test -json -p=%d -race -count=1 -timeout 75m m/b m/d m/c m/e m/a > "$SHINSOKU_RESULTS"`, 4*runtime.GOMAXPROCS(0))}
		if got := commands(p); !slices.Equal(got, want) {
			t.Fatalf("cache %q: commands =\n%s\nwant one go test running shards x GOMAXPROCS packages at once:\n%s", cache, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

func TestTwoPackagesInTwoShardsOnOneMachineRunAsOneGoTest(t *testing.T) {
	r := fakeRunner{"/repo/sub|go list -race ./...": "m/a\nm/b\n"}
	req := port.SplitRequest{Step: step(port.Split{Shards: 4}), Root: "/repo", Fallback: 2, OneMachine: true, GoCache: warmCache(t)}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`go test -json -race -count=1 -timeout 75m m/a m/b > "$SHINSOKU_RESULTS"`}
	if got := commands(p); !slices.Equal(got, want) {
		t.Fatalf("commands =\n%s\nwant one go test: two shards of one package each would compile the shared closure twice\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestShardsThatWouldRunInWavesSayWhyAndListOnce(t *testing.T) {
	r := &spawns{fakeRunner: runner()}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), wavesRequest(2))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Note, "its 4 shards would share this machine, 2 at a time") || p.Whole || len(p.Layout) != 0 {
		t.Fatalf("plan %+v: want a checked unsplit run that says why and keeps no shard layout", p)
	}
	if n := r.count("go list "); n != 1 {
		t.Fatalf("%d go list calls, want 1: %q", n, r.got)
	}
	if n := r.count("go test "); n != 0 {
		t.Fatalf("%d go test spawns while planning, want 0: %q", n, r.got)
	}
	if !slices.Equal(p.Shards[0].Units, []string{"m/b", "m/d", "m/c", "m/e", "m/a"}) || !slices.Equal(p.Units.All, p.Shards[0].Units) {
		t.Fatalf("units %v of %v, want every listed package in the run order", p.Shards[0].Units, p.Units.All)
	}
}

func TestLocalShardsKeepsTheSplitOnOneMachine(t *testing.T) {
	req := wavesRequest(2)
	req.Step.Split.Options["local"] = []string{"shards"}
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
	if err != nil || len(p.Shards) != 4 {
		t.Fatalf("plan %+v err %v, want the 4 shards asked for with local: shards", p, err)
	}
	req.Step.Split.Options["local"] = []string{"many"}
	if _, err := (gotest.Splitter{}).Whole(req.Step); err == nil || !strings.Contains(err.Error(), "not one or shards") {
		t.Fatalf("err %v, want local refused unless one or shards", err)
	}
}

func TestShardsNotOnOneMachineStaySplitAndVerifyStillProvesTheSplit(t *testing.T) {
	req := wavesRequest(2)
	req.OneMachine = false
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 || strings.Contains(p.Note, "share this machine") {
		t.Fatalf("plan %+v, want the 4 shards asked for when they do not share one machine", p)
	}
	v, err := gotest.Splitter{Runner: runner()}.Verify(t.Context(), wavesRequest(2))
	if err != nil || len(v.Shards) != 4 {
		t.Fatalf("verify %+v err %v, want the 4-shard split proven, not the one-machine run", v, err)
	}
}

func TestACutPackageKeepsItsShardsWhenTheyAllRunAtOnceOnOneMachine(t *testing.T) {
	dir := countModule(t)
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Shards: 3,
		Options: map[string][]string{"flags": {"-count=1"}, "tests": {"true"}, "min": {"1h"}}}}
	times := map[string]time.Duration{"example.com/k/big": 7 * time.Second, "example.com/k/s1": time.Second, "example.com/k/s2": time.Second, "example.com/k/late": time.Second}
	for _, name := range []string{"A", "B", "C", "D", "E", "F", "Fails"} {
		times["example.com/k/big Test"+name] = time.Second
	}
	plan := func(jobs int) port.SplitPlan {
		t.Helper()
		p, err := gotest.Splitter{Runner: gotest.CLI{Environ: environ}}.Plan(t.Context(), port.SplitRequest{Step: s, Root: dir, Times: times, Fallback: jobs, OneMachine: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(4); len(p.Shards) != 3 || len(p.Cut) != 1 || strings.Contains(p.Note, "share this machine") {
		t.Fatalf("%d shards, cut %v, note %q: 3 shards that all run at once keep the cut package's tests side by side", len(p.Shards), p.Cut, p.Note)
	}
	if p := plan(2); len(p.Shards) != 1 || !strings.Contains(p.Note, "share this machine, 2 at a time") {
		t.Fatalf("%d shards, note %q: shards that would run in waves still run as one go test, cut or not", len(p.Shards), p.Note)
	}
}
