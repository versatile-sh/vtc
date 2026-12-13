package shard_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/core/plan"
	"github.com/versatile-sh/vtc/core/shard"
	"github.com/versatile-sh/vtc/port"
)

func gate() port.Gate {
	return port.Gate{Name: "check", Steps: []port.Step{
		{ID: "tools", Run: []string{"make tools"}},
		{ID: "test", Run: []string{"go test ./..."}, Dir: "sub", Env: map[string]string{"A": "1"}, Needs: []string{"tools"}, Timeout: time.Minute, Isolate: port.IsolateWorktree, Split: &port.Split{By: "gotest", Target: 2 * time.Minute}},
		{ID: "report", Run: []string{"make report"}, Needs: []string{"test", "tools"}},
	}}
}

func plans(n int) map[string]port.SplitPlan {
	p := port.SplitPlan{Balanced: true}
	for i := range n {
		p.Shards = append(p.Shards, port.Shard{Run: []string{"shard " + string(rune('a'+i))}, Estimate: time.Duration(100-i) * time.Second})
	}
	return map[string]port.SplitPlan{"test": p}
}

func ids(g port.Gate) []string {
	var out []string
	for _, s := range g.Steps {
		out = append(out, s.ID)
	}
	return out
}

func TestIDsAreStableAndZeroPadded(t *testing.T) {
	cases := []struct {
		i, n int
		want string
	}{{0, 1, "test#01"}, {8, 9, "test#09"}, {9, 12, "test#10"}, {0, 120, "test#001"}, {119, 120, "test#120"}}
	for _, c := range cases {
		if got := shard.ID("test", c.i, c.n); got != c.want {
			t.Errorf("ID(test, %d, %d) = %s, want %s", c.i, c.n, got, c.want)
		}
	}
}

func TestExpandInheritsTheStepAndFansNeedsIn(t *testing.T) {
	out, sums, err := shard.Expand(gate(), plans(3))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"tools", "test#01", "test#02", "test#03", "report"}; !slices.Equal(ids(out), want) {
		t.Fatalf("ids = %v, want %v", ids(out), want)
	}
	for _, s := range out.Steps[1:4] {
		if s.Dir != "sub" || s.Env["A"] != "1" || !slices.Equal(s.Needs, []string{"tools"}) || s.Timeout != time.Minute || s.Isolate != port.IsolateWorktree || s.SplitOf != "test" || s.Splitter != "gotest" || s.Split != nil {
			t.Errorf("shard %+v does not inherit the step", s)
		}
	}
	if got := out.Steps[4].Needs; !slices.Equal(got, []string{"test#01", "test#02", "test#03", "tools"}) {
		t.Fatalf("report needs %v, want every shard and tools", got)
	}
	if len(sums) != 1 || sums[0].Shards != 3 || sums[0].Max != 100*time.Second || sums[0].Min != 98*time.Second || !sums[0].Balanced {
		t.Fatalf("summary %+v", sums)
	}
	if waves := plan.Waves(out); len(waves) != 3 || len(waves[1].Steps) != 3 {
		t.Fatalf("waves %+v: the shards must run together, after tools and before report", waves)
	}
}

func TestExpandIsDeterministic(t *testing.T) {
	a, _, errA := shard.Expand(gate(), plans(4))
	b, _, errB := shard.Expand(gate(), plans(4))
	if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("two expansions of the same plan differ:\n%+v\n%+v", a, b)
	}
}

func TestExpandWarnsWhenALockSerializesShards(t *testing.T) {
	g := gate()
	g.Steps[1].Locks = []string{"gocache"}
	_, sums, err := shard.Expand(g, plans(2))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sums[0].Note, "share the lock gocache") {
		t.Fatalf("note %q", sums[0].Note)
	}
}

func TestExpandRefusesAStepWithoutShards(t *testing.T) {
	_, _, err := shard.Expand(gate(), nil)
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), `step "test" has no shards`) {
		t.Fatalf("err = %v", err)
	}
}

func TestWholeKeepsOneStepWithTheUnsplitCommand(t *testing.T) {
	out := shard.Whole(gate(), map[string][]string{"test": {"go test -json ./... > out"}})
	if want := []string{"tools", "test", "report"}; !slices.Equal(ids(out), want) {
		t.Fatalf("ids %v", ids(out))
	}
	s := out.Steps[1]
	if !slices.Equal(s.Run, []string{"go test -json ./... > out"}) || s.SplitOf != "test" || s.Splitter != "gotest" || s.Split != nil {
		t.Fatalf("whole step %+v", s)
	}
	if gate().Steps[1].Split == nil {
		t.Fatal("the input gate was changed")
	}
}
