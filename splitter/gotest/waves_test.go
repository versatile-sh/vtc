package gotest_test

import (
	"context"
	"fmt"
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
	return port.SplitRequest{Step: step(port.Split{Shards: 4}), Root: "/repo", Times: times, Fallback: jobs}
}

func TestShardsThatWouldRunInWavesRunAsOneGoTestLongestFirst(t *testing.T) {
	r := &spawns{fakeRunner: runner()}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), wavesRequest(2))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{fmt.Sprintf(`go test -json -p=%d -race -count=1 -timeout 75m m/b m/d m/c m/e m/a > "$SHINSOKU_RESULTS"`, 2*runtime.GOMAXPROCS(0))}
	if got := commands(p); !slices.Equal(got, want) {
		t.Fatalf("commands =\n%s\nwant one go test running jobs x GOMAXPROCS packages at once, longest recorded first, m/e unmeasured at the median:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(p.Note, "its 4 shards would run in waves of 2") || p.Whole || len(p.Layout) != 0 {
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

func TestShardsThatAllRunAtOnceStaySplitAndVerifyStillProvesTheSplit(t *testing.T) {
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), wavesRequest(4))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 || strings.Contains(p.Note, "waves") {
		t.Fatalf("plan %+v, want the 4 shards asked for when 4 jobs run them together", p)
	}
	v, err := gotest.Splitter{Runner: runner()}.Verify(t.Context(), wavesRequest(2))
	if err != nil || len(v.Shards) != 4 {
		t.Fatalf("verify %+v err %v, want the 4-shard split proven, not the one-machine run", v, err)
	}
}
