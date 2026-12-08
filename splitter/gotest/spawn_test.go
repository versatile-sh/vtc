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

func TestFreshAddsCountOneToTheFlagsAndTheRunAndLeavesAFreshStepAlone(t *testing.T) {
	st := step(port.Split{Target: time.Minute, Options: map[string][]string{"packages": {"./..."}, "flags": {"-race -timeout 75m"}}})
	st.Run = []string{"go test -race -timeout 75m ./..."}
	fresh := gotest.Splitter{}.Fresh(st)
	if got := fresh.Run[0]; got != "go test -race -timeout 75m -count=1 ./..." {
		t.Fatalf("run %q, want -count=1 last", got)
	}
	if _, err := (gotest.Splitter{}).Whole(fresh); err != nil {
		t.Fatalf("the fresh step must stay a valid split step: %v", err)
	}
	if strings.Join(st.Split.Options["flags"], " ") != "-race -timeout 75m" {
		t.Fatalf("the original step changed: %v", st.Split.Options)
	}
	again := gotest.Splitter{}.Fresh(fresh)
	if again.Run[0] != fresh.Run[0] {
		t.Fatalf("a step that ends on -count=1 must stay as it is: %q", again.Run[0])
	}
}

func TestFreshWorksForAStepWithNoOptions(t *testing.T) {
	st := port.Step{ID: "test", Run: []string{"go test ./..."}, Split: &port.Split{By: gotest.Name, Target: time.Minute}}
	fresh := gotest.Splitter{}.Fresh(st)
	if fresh.Run[0] != "go test -count=1 ./..." {
		t.Fatalf("run %q, want go test -count=1 ./...", fresh.Run[0])
	}
}
