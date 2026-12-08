package gotest_test

import (
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

func TestAnExplicitShardCountRunsUnsplitWhenTheRecordedTimeCannotPayForIt(t *testing.T) {
	times := map[string]time.Duration{"m/a": 50 * time.Millisecond, "m/b": 50 * time.Millisecond, "m/c": 50 * time.Millisecond, "m/d": 50 * time.Millisecond, "m/e": 50 * time.Millisecond}
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), port.SplitRequest{Step: step(port.Split{Shards: 4}), Root: "/repo", Times: times})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 1 || !strings.Contains(p.Note, "runs unsplit") {
		t.Fatalf("%d shards, note %q: want one unsplit shard for 250ms of recorded tests over 4 explicit shards", len(p.Shards), p.Note)
	}
}

func TestAnExplicitShardCountStaysWhenTheRecordedTimeCanPayForIt(t *testing.T) {
	times := map[string]time.Duration{"m/a": 10 * time.Second, "m/b": 10 * time.Second, "m/c": 10 * time.Second, "m/d": 10 * time.Second, "m/e": 10 * time.Second}
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), port.SplitRequest{Step: step(port.Split{Shards: 4}), Root: "/repo", Times: times})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 {
		t.Fatalf("%d shards, want the 4 asked for", len(p.Shards))
	}
}

func TestAnExplicitShardCountWithAMinStaysAsChosen(t *testing.T) {
	times := map[string]time.Duration{"m/a": 50 * time.Millisecond, "m/b": 50 * time.Millisecond, "m/c": 50 * time.Millisecond, "m/d": 50 * time.Millisecond, "m/e": 50 * time.Millisecond}
	st := step(port.Split{Shards: 4, Options: map[string][]string{"packages": {"./..."}, "flags": {"-race -count=1 -timeout 75m"}, "min": {"1s"}}})
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), port.SplitRequest{Step: st, Root: "/repo", Times: times})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 {
		t.Fatalf("%d shards, want the 4 asked for: a min is the owner taking control of the split", len(p.Shards))
	}
}
