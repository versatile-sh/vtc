package app

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/ci"
)

type lineExecutor struct{ runs []string }

func (l *lineExecutor) Execute(_ context.Context, inv port.Invocation) port.Outcome {
	l.runs = append(l.runs, inv.Step.Run...)
	return port.Outcome{Status: schema.StatusPassed}
}

func TestAShardCommandOverTheArgumentLimitRunsFromAScript(t *testing.T) {
	ex := &lineExecutor{}
	env := Env{Temp: t.TempDir(), Registry: Registry{Executors: map[string]port.Executor{"local": ex}}}
	names := make([]string, 3000)
	for i := range names {
		names[i] = "TestGenerated" + strings.Repeat("x", 20) + string(rune('a'+i%26)) + strings.Repeat("y", i%7)
	}
	invs := []ci.Invocation{{Packages: []string{"m/small"}}, {Packages: []string{"m/big"}, Run: "^(" + strings.Join(names, "|") + ")$"}}
	dir := t.TempDir()
	var rec ci.Record
	if _, _, err := runShard(t.Context(), env, ciTarget{step: port.Step{ID: "test"}, flags: "-count=1"}, []ci.Lane{{Invocations: invs}}, dir, 0, false, &rec); err != nil {
		t.Fatal(err)
	}
	if len(ex.runs) != 2 || strings.HasPrefix(ex.runs[0], "sh ") || !strings.HasPrefix(ex.runs[1], "sh '") {
		t.Fatalf("runs: %.120q", ex.runs)
	}
	path := strings.Trim(strings.TrimPrefix(ex.runs[1], "sh "), "'")
	script, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(script), names[2999]) || !strings.HasPrefix(path, dir) {
		t.Fatalf("script %s: %v", path, err)
	}
}

func TestInputsReadsTheTaskDirAndShardUnitsOfARealCIPlan(t *testing.T) {
	plan := ci.Plan{Schema: ci.Schema, Task: "test", Dir: "sub", Shards: []ci.Shard{{Index: 0, Units: []string{"m/b", "m/a"}}, {Index: 1, Units: []string{"m/c TestX"}}}}
	data, err := plan.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var got planShard
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Task != "test" || got.Dir != "sub" || len(got.Shards) != 2 || got.Shards[1].Index != 1 ||
		!slices.Equal(got.Shards[0].Units, []string{"m/b", "m/a"}) || !slices.Equal(got.Shards[1].Units, []string{"m/c TestX"}) {
		t.Fatalf("inputs read %+v from the plan file %s", got, data)
	}
}
