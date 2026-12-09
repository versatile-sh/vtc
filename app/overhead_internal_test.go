package app

import (
	"io"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func TestASplitShardRecordsItsPerPackageOverheadForTheNextPlan(t *testing.T) {
	env := Env{Dir: t.TempDir()}
	c := newCollector(env)
	ran := port.ShardResults{Times: map[string]time.Duration{"m/a": 300 * time.Millisecond, "m/b": 100 * time.Millisecond},
		Packages: []port.TestResult{{Name: "m/a", Result: "pass", Package: "m/a"}, {Name: "m/b", Result: "pass", Package: "m/b"}}}
	shard := port.Step{ID: "test#01", SplitOf: "test", Splitter: "gotest"}
	c.record(shard, ran)
	c.overhead("test", schema.StepRun{ID: "test#01", WallMS: 1000}, ran)
	c.overhead("test", schema.StepRun{ID: "test#02", WallMS: 1000, ReusedFrom: "earlier"}, ran)
	cached := ran
	cached.Packages = []port.TestResult{{Name: "m/a", Package: "m/a", Cached: true}}
	c.overhead("test", schema.StepRun{ID: "test#03", WallMS: 1000}, cached)
	c.save(t.Context(), io.Discard, func(s string) string { return s })
	got, ok := env.times().Overhead("test", "gotest")
	if !ok || got != 300*time.Millisecond {
		t.Fatalf("overhead %s %v, want 300ms: (1s wall - 400ms of tests) / 2 packages, replayed shards and cached packages left out", got, ok)
	}
	req, err := env.request(port.Step{ID: "test", Split: &port.Split{By: "gotest"}}, 2, nil, nil, io.Discard)
	if err != nil || req.Overhead != 300*time.Millisecond {
		t.Fatalf("request overhead %s err %v, want the learned 300ms", req.Overhead, err)
	}
}
