package ci_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

const nestedSource = `package fx

import (
	"fmt"
	"testing"
	"time"
)

func TestNested(t *testing.T) {
	t.Parallel()
	t.Run("fixtures", func(t *testing.T) {
		t.Parallel()
		for i := 0; i < 5; i++ {
			t.Run(fmt.Sprintf("upstream/check%d", i), func(t *testing.T) {
				t.Parallel()
				time.Sleep(20 * time.Millisecond)
			})
		}
		t.Run("extra", func(t *testing.T) {
			for i := 0; i < 5; i++ {
				t.Run(fmt.Sprintf("check%d", i), func(t *testing.T) {
					t.Parallel()
					time.Sleep(20 * time.Millisecond)
				})
			}
		})
	})
}

func TestOther(t *testing.T) { time.Sleep(10 * time.Millisecond) }
`

func nestedStream() []byte {
	var b strings.Builder
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	ev := func(action, test string, secs, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":"m/p","Test":%q`, at(secs), action, test)
		if elapsed > 0 {
			fmt.Fprintf(&b, `,"Elapsed":%v`, elapsed)
		}
		b.WriteString("}\n")
	}
	leaves := map[string][]string{"fixtures/upstream": {"a", "b", "c"}, "fixtures/extra": {"d", "e"}}
	groups := []string{"fixtures/upstream", "fixtures/extra"}
	ev("run", "TestN", 0, 0)
	ev("pause", "TestN", 0, 0)
	ev("cont", "TestN", 60, 0)
	ev("run", "TestN/fixtures", 60, 0)
	ev("pause", "TestN/fixtures", 60, 0)
	ev("cont", "TestN/fixtures", 60.5, 0)
	for _, g := range groups {
		ev("run", "TestN/"+g, 60.6, 0)
		for _, l := range leaves[g] {
			ev("run", "TestN/"+g+"/"+l, 61, 0)
			ev("pause", "TestN/"+g+"/"+l, 61, 0)
		}
	}
	for _, g := range groups {
		for _, l := range leaves[g] {
			ev("cont", "TestN/"+g+"/"+l, 62, 0)
		}
	}
	for _, g := range groups {
		for _, l := range leaves[g] {
			ev("pass", "TestN/"+g+"/"+l, 100, 10)
		}
		ev("pass", "TestN/"+g, 100, 0.1)
	}
	ev("pass", "TestN/fixtures", 100, 0.5)
	ev("pass", "TestN", 100, 0.02)
	b.WriteString(`{"Action":"pass","Package":"m/p","Elapsed":100}` + "\n")
	return []byte(b.String())
}

func TestATopLevelParallelTestWithOneChildIsTimedByTheChildrenOfThatChild(t *testing.T) {
	st, err := ci.ReadStream(nestedStream())
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestN"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 100*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	span := 100 - 60.6
	for unit, want := range map[string]float64{"m/p TestN/fixtures/upstream": span * 30 / 50, "m/p TestN/fixtures/extra": span * 20 / 50, "m/p TestN/": 0.6} {
		d, ok := f.Predict(unit)
		if !ok || d.Seconds() < want-0.01 || d.Seconds() > want+0.01 {
			t.Errorf("%s: %v %v, want %.2fs", unit, d, ok, want)
		}
	}
	if d, ok := f.Predict("m/p TestN"); !ok || d.Seconds() < 39.9 {
		t.Errorf("the whole test is %v %v, want its wall of 40s", d, ok)
	}
	for _, unit := range []string{"m/p TestN/fixtures", "m/p TestN/fixtures/upstream/a"} {
		if _, ok := f.Predict(unit); ok {
			t.Errorf("%s was timed", unit)
		}
	}
}

func nestedPlan(t *testing.T, extra map[string]int64) ci.Plan {
	t.Helper()
	ms := map[string]int64{"m/p TestN": 40000, "m/p TestN/": 600, "m/p TestN/fixtures/upstream": 24000, "m/p TestN/fixtures/extra": 16000, "m/p TestSmall": 10}
	for k, v := range extra {
		ms[k] = v
	}
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestN", "TestSmall"}}), CutTests: true, Subtests: true, Times: times(t, ms), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAPlanCutsATestAtTheDepthWhereItsSubtestsFork(t *testing.T) {
	p := nestedPlan(t, nil)
	if got := p.Subtests["m/p"]["TestN"]; !slices.Equal(got, []string{"fixtures/extra", "fixtures/upstream"}) {
		t.Fatalf("frozen %v", got)
	}
	var run, skip []string
	for i := range p.Shards {
		invs, err := p.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range invs {
			run, skip = append(run, inv.Run), append(skip, inv.Skip)
		}
	}
	joined := strings.Join(run, " ")
	if !strings.Contains(joined, `^TestN$/^fixtures$/^(`) || !strings.Contains(joined, "upstream") || !strings.Contains(joined, "extra") {
		t.Errorf("run patterns %q", run)
	}
}

func TestTheRemainderOfANestedCutSkipsEveryUnitAtItsOwnLevel(t *testing.T) {
	p := nestedPlan(t, map[string]int64{"m/p TestN/fixtures/upstream/c0": 12000, "m/p TestN/fixtures/upstream/c1": 12000})
	if got := p.Subtests["m/p"]["TestN"]; !slices.Equal(got, []string{"fixtures/extra", "fixtures/upstream/c0", "fixtures/upstream/c1"}) {
		t.Fatalf("frozen %v", got)
	}
	for i := range p.Shards {
		if !slices.Contains(p.Shards[i].Units, "m/p TestN/") {
			continue
		}
		invs, err := p.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		var runs, skips []string
		for _, inv := range invs {
			runs, skips = append(runs, inv.Run), append(skips, inv.Skip)
		}
		for _, want := range []string{`^(TestN)$`, `^TestN$/^(fixtures)$`, `^TestN$/^fixtures$/^(upstream)$`} {
			if !slices.Contains(runs, want) {
				t.Errorf("no invocation runs %q: %q", want, runs)
			}
		}
		if !slices.Contains(skips, `^TestN$/^(fixtures)$`) {
			t.Errorf("the root invocation does not skip the fixtures subtree: %q", skips)
		}
		if !slices.ContainsFunc(skips, func(k string) bool {
			return strings.HasPrefix(k, `^TestN$/^fixtures$/^(`) && strings.Contains(k, "upstream")
		}) {
			t.Errorf("no invocation skips the upstream group below fixtures: %q", skips)
		}
		return
	}
	t.Fatal("no shard holds the remainder")
}

func TestAShallowerUnitOfAnOlderRunDoesNotOverlapTheDeeperOnes(t *testing.T) {
	p := nestedPlan(t, map[string]int64{"m/p TestN/fixtures": 40000})
	if got := p.Subtests["m/p"]["TestN"]; !slices.Equal(got, []string{"fixtures/extra", "fixtures/upstream"}) {
		t.Fatalf("frozen %v", got)
	}
}

func TestANestedCutRunsEveryLeafExactlyOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shard commands are sh words")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module " + fixturePkg + "\n\ngo 1.22\n", "fx_test.go": nestedSource} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	full := runGo(t, dir, "go test -json -count=1 "+fixturePkg)
	want := leaves(t, full)
	if len(want["TestNested/fixtures/upstream/check4"]) != 1 || len(want["TestNested/fixtures/extra/check0"]) != 1 {
		t.Fatalf("the full run lacks the nested leaves: %v", want)
	}
	ms := map[string]int64{fixturePkg + " TestNested": 40000, fixturePkg + " TestNested/": 600, fixturePkg + " TestNested/fixtures/upstream/check0": 8000,
		fixturePkg + " TestNested/fixtures/upstream/check1": 8000, fixturePkg + " TestNested/fixtures/extra": 16000, fixturePkg + " TestOther": 10}
	plan, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{fixturePkg},
		Declared: decl(map[string][]string{fixturePkg: {"TestNested", "TestOther"}}), CutTests: true, Subtests: true, Times: times(t, ms), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Subtests[fixturePkg]["TestNested"]) != 3 {
		t.Fatalf("the plan froze %v", plan.Subtests[fixturePkg])
	}
	data, err := plan.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var streams [][]byte
	var records []ci.Record
	for i := range plan.Shards {
		invs, err := plan.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		var stream []byte
		for _, inv := range invs {
			stream = append(stream, runGo(t, dir, inv.Command("-count=1"))...)
		}
		streams = append(streams, stream)
		st, err := ci.ReadStream(stream)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: plan.Task, Shard: i, Of: len(plan.Shards),
			Identity: plan.Identity, Passed: len(st.Failed) == 0, Packages: st.Packages, Tests: st.Tests,
			Subtests: st.PlannedSubtests(plan), Failed: st.Failed})
	}
	got := leaves(t, streams...)
	for name, results := range want {
		if strings.Count(name, "/") >= 2 || name == "TestOther" {
			if len(got[name]) != 1 || got[name][0] != results[0] {
				t.Errorf("%s: full run %v, shards %v (want one run)", name, results, got[name])
			}
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s ran in a shard and not in the full run", name)
		}
	}
	v := ci.Check(plan, ci.ID(data), records)
	if !v.Complete || len(v.Problems) > 0 || len(v.Gone) > 0 {
		t.Fatalf("check: complete %v, problems %v, gone %v", v.Complete, v.Problems, v.Gone)
	}
}
