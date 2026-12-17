package ci_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

const fixturePkg = "example.com/fx"

const fixtureSource = `package fx

import (
	"fmt"
	"testing"
	"time"
)

func leaf(t *testing.T) {}

func TestTable(t *testing.T) {
	names := []string{"plain", "with space", "paren(s)", "pipe|bar", "star*", "brackets[1]", "quest?", "slash/inner",
		"tab\there", "uni é", "dup", "dup", "caret^", "dollar$", "back\\slash", "boom", "brand new"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Run("nested one", leaf)
			t.Run("nested two", leaf)
			if name == "boom" {
				t.Fail()
			}
		})
	}
}

func TestOther(t *testing.T) {
	t.Run("a", leaf)
	t.Run("b", leaf)
	t.Run("c", leaf)
}

func TestSmall(t *testing.T) {}

func TestParallel(t *testing.T) {
	for i := 0; i < 12; i++ {
		t.Run(fmt.Sprintf("par %02d", i), func(t *testing.T) {
			t.Parallel()
			time.Sleep(time.Duration(5+i) * time.Millisecond)
			t.Run("inner", leaf)
		})
	}
}
`

type streamEvent struct {
	Action  string
	Package string
	Test    string
}

func runGo(t *testing.T, dir, command string) []byte {
	t.Helper()
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOWORK=off")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	return out.Bytes()
}

func leaves(t *testing.T, streams ...[]byte) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, data := range streams {
		for line := range strings.Lines(string(data)) {
			var e streamEvent
			if json.Unmarshal([]byte(line), &e) != nil || e.Test == "" {
				continue
			}
			if e.Action == "pass" || e.Action == "fail" || e.Action == "skip" {
				out[e.Test] = append(out[e.Test], e.Action)
			}
		}
	}
	return out
}

func fixtureTimes(t *testing.T, full []byte, drop string) timing.File {
	t.Helper()
	st, err := ci.ReadStream(full)
	if err != nil {
		t.Fatal(err)
	}
	ms := map[string]int64{
		fixturePkg + " TestTable": 20000, fixturePkg + " TestOther": 200, fixturePkg + " TestSmall": 10, fixturePkg + " TestParallel": 12000, fixturePkg + " TestParallel/": 50,
		fixturePkg + " TestTable/": 50,
	}
	for _, r := range st.Subtests[fixturePkg] {
		if (strings.HasPrefix(r.Name, "TestTable/") || strings.HasPrefix(r.Name, "TestParallel/")) && r.Name != drop {
			ms[fixturePkg+" "+r.Name] = 1000
		}
	}
	return times(t, ms)
}

func TestSubtestCutRunsEverySubtestExactlyOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shard commands are sh words")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module " + fixturePkg + "\n\ngo 1.22\n", "fx_test.go": fixtureSource} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	full := runGo(t, dir, "go test -json -count=1 "+fixturePkg)
	want := leaves(t, full)
	if len(want["TestTable/brand_new"]) != 1 || len(want["TestTable/dup#01"]) != 1 || len(want["TestTable/slash/inner/nested_one"]) != 1 {
		t.Fatalf("the full run lacks the fixture's subtests: %v", slices.Sorted(func(yield func(string) bool) {
			for k := range want {
				if !yield(k) {
					return
				}
			}
		}))
	}
	plan, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{fixturePkg},
		Declared: decl(map[string][]string{fixturePkg: {"TestOther", "TestParallel", "TestSmall", "TestTable"}}), CutTests: true, Subtests: true,
		Times: fixtureTimes(t, full, "TestTable/brand_new"), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	frozen := plan.Subtests[fixturePkg]["TestTable"]
	if len(frozen) < 10 || slices.Contains(frozen, "brand_new") || !slices.Contains(frozen, "pipe|bar") {
		t.Fatalf("the plan froze %v", frozen)
	}
	data, err := plan.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ci.ParsePlan(data); err != nil {
		t.Fatalf("the plan does not parse back: %v", err)
	}
	var streams [][]byte
	var records []ci.Record
	holders := 0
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
		if len(st.Tests[fixturePkg]) > 0 && slices.ContainsFunc(st.Tests[fixturePkg], func(r ci.Result) bool { return r.Name == "TestTable" }) {
			holders++
		}
		records = append(records, ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: plan.Task, Shard: i, Of: len(plan.Shards),
			Identity: plan.Identity, Passed: len(st.Failed) == 0, Packages: st.Packages, Tests: st.Tests,
			Subtests: st.PlannedSubtests(plan), Failed: st.Failed})
	}
	got := leaves(t, streams...)
	if holders < 2 {
		t.Fatalf("TestTable ran in %d shards, the cut did not spread it", holders)
	}
	for name, results := range want {
		if _, split := plan.Subtests[fixturePkg][name]; split {
			if len(got[name]) < 2 || (name == "TestTable" && !slices.Contains(got[name], "fail")) {
				t.Errorf("%s: shards %v, want a run in each shard that holds a piece", name, got[name])
			}
			continue
		}
		if len(got[name]) != 1 || got[name][0] != results[0] {
			t.Errorf("%s: full run %v, shards %v (want one run)", name, results, got[name])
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

func subtestPlan(t *testing.T) (ci.Plan, string) {
	t.Helper()
	ms := map[string]int64{"m/p TestBig": 60000, "m/p TestTiny": 10, "m/p TestBig/": 100}
	for _, s := range []string{"a", "b", "c", "d", "e", "f"} {
		ms["m/p TestBig/"+s] = 10000
	}
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestBig", "TestTiny"}}), CutTests: true, Subtests: true, Times: times(t, ms), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	data, err := p.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return p, ci.ID(data)
}

func TestSubtestCutWritesRunAndSkipPatterns(t *testing.T) {
	p, _ := subtestPlan(t)
	if len(p.Subtests["m/p"]["TestBig"]) != 6 {
		t.Fatalf("subtests %v", p.Subtests)
	}
	var onlySubs, remainder, subUnits int
	for i, s := range p.Shards {
		invs, err := p.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range s.Units {
			if strings.HasPrefix(u, "m/p TestBig/") {
				subUnits++
			}
		}
		for _, inv := range invs {
			cmd := inv.Command("-count=1")
			switch {
			case inv.Skip != "":
				remainder++
				if !strings.Contains(cmd, "-skip") || !strings.Contains(inv.Run, "TestBig") {
					t.Errorf("remainder command %s", cmd)
				}
			case strings.Contains(inv.Run, "$/^("):
				onlySubs++
			}
		}
	}
	if subUnits != 7 || remainder > 1 || onlySubs+remainder < 2 {
		t.Fatalf("sub units %d, remainder invocations with a skip %d, sub-only invocations %d", subUnits, remainder, onlySubs)
	}
}

func TestSubtestCutFallsBackToWholeTestsWithoutHistory(t *testing.T) {
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestBig", "TestTiny"}}), CutTests: true, Subtests: true,
		Times: times(t, map[string]int64{"m/p TestBig": 60000, "m/p TestTiny": 10}), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	if p.Subtests != nil {
		t.Fatalf("subtests frozen with no history: %v", p.Subtests)
	}
	for _, s := range p.Shards {
		for _, u := range s.Units {
			if strings.Contains(strings.TrimPrefix(u, "m/p"), "/") {
				t.Fatalf("unit %q cuts below a test", u)
			}
		}
	}
}

func recordFor(p ci.Plan, id string, shard int, subs ...string) ci.Record {
	r := ci.Record{Schema: ci.Schema, Plan: id, Task: p.Task, Shard: shard, Of: len(p.Shards), Identity: p.Identity, Passed: true,
		Packages: []ci.Result{{Name: "m/p", Result: "pass"}}, Tests: map[string][]ci.Result{"m/p": {{Name: "TestBig", Result: "pass"}}},
		Subtests: map[string][]ci.Subtest{}}
	if slices.ContainsFunc(p.Shards[shard].Units, func(u string) bool { return u == "m/p TestTiny" }) {
		r.Tests["m/p"] = append(r.Tests["m/p"], ci.Result{Name: "TestTiny", Result: "pass"})
	}
	for _, s := range subs {
		r.Subtests["m/p"] = append(r.Subtests["m/p"], ci.Subtest{Name: "TestBig/" + s, Result: "pass"})
	}
	return r
}

func shardSubs(p ci.Plan, shard int) []string {
	var out []string
	for _, u := range p.Shards[shard].Units {
		if sub, ok := strings.CutPrefix(u, "m/p TestBig/"); ok && sub != "" {
			out = append(out, sub)
		}
	}
	return out
}

func TestCheckCountsEverySubtestOnceAndCatchesDropsAndRepeats(t *testing.T) {
	p, id := subtestPlan(t)
	var records []ci.Record
	for i := range p.Shards {
		records = append(records, recordFor(p, id, i, shardSubs(p, i)...))
	}
	if v := ci.Check(p, id, records); !v.Complete || len(v.Gone) > 0 {
		t.Fatalf("a faithful run: %v gone %v", v.Problems, v.Gone)
	}
	var holder, other = -1, -1
	for i := range p.Shards {
		if slices.Contains(p.Shards[i].Units, "m/p TestBig/") {
			holder = i
		} else if len(shardSubs(p, i)) > 0 {
			other = i
		}
	}
	if holder < 0 || other < 0 {
		t.Fatalf("shards %v", p.Shards)
	}
	with := func(shard int, name string) []ci.Record {
		out := slices.Clone(records)
		out[shard].Subtests = map[string][]ci.Subtest{"m/p": append(slices.Clone(out[shard].Subtests["m/p"]), ci.Subtest{Name: "TestBig/" + name, Result: "pass"})}
		return out
	}
	if v := ci.Check(p, id, with(other, "zzz_new")); v.Complete {
		t.Fatalf("a subtest that is not planned ran in a shard without the remainder: %v", v.Problems)
	}
	if v := ci.Check(p, id, with(holder, "brand_new")); !v.Complete {
		t.Fatalf("a new subtest in the remainder shard: %v", v.Problems)
	}
	twice := with(holder, "brand_new")
	twice[other].Subtests = map[string][]ci.Subtest{"m/p": append(slices.Clone(twice[other].Subtests["m/p"]), ci.Subtest{Name: "TestBig/brand_new", Result: "pass"})}
	if v := ci.Check(p, id, twice); v.Complete {
		t.Fatalf("a new subtest that ran in two shards: %v", v.Problems)
	}
	dropped := slices.Clone(records)
	dropped[other].Subtests = nil
	if v := ci.Check(p, id, dropped); v.Complete {
		t.Fatalf("a shard whose planned subtests all went unrun: %v", v.Problems)
	}
	gone := slices.Clone(records)
	subs := shardSubs(p, other)
	if len(subs) > 1 {
		gone[other] = recordFor(p, id, other, subs[1:]...)
		if v := ci.Check(p, id, gone); !v.Complete || len(v.Gone) != 1 {
			t.Fatalf("one planned subtest absent from the tree: complete %v gone %v problems %v", v.Complete, v.Gone, v.Problems)
		}
	}
}

func TestShardTimesKeepSubtestsOfSlowTests(t *testing.T) {
	stream := []byte(`{"Action":"run","Package":"m/p","Test":"TestHeavy"}
{"Action":"pass","Package":"m/p","Test":"TestHeavy/a","Elapsed":3}
{"Action":"pass","Package":"m/p","Test":"TestHeavy/b","Elapsed":4}
{"Action":"pass","Package":"m/p","Test":"TestHeavy/b/deep","Elapsed":4}
{"Action":"pass","Package":"m/p","Test":"TestHeavy","Elapsed":8}
{"Action":"pass","Package":"m/p","Test":"TestLight/a","Elapsed":0.1}
{"Action":"pass","Package":"m/p","Test":"TestLight","Elapsed":0.2}
{"Action":"pass","Package":"m/p","Elapsed":9}
`)
	st, err := ci.ReadStream(stream)
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestHeavy", "TestLight"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 9*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for unit, ms := range map[string]int64{"m/p TestHeavy/a": 3000, "m/p TestHeavy/b": 4000, "m/p TestHeavy/": 1000} {
		got, ok := f.Predict(unit)
		if !ok || got.Milliseconds() != ms {
			t.Errorf("%s: %v %v, want %dms", unit, got, ok, ms)
		}
	}
	for _, unit := range []string{"m/p TestLight/a", "m/p TestLight/", "m/p TestHeavy/b/deep"} {
		if _, ok := f.Predict(unit); ok {
			t.Errorf("%s was timed", unit)
		}
	}
	off, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), false, 9*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := off.Predict("m/p TestHeavy/a"); ok {
		t.Fatal("subtests timed although the plan does not cut by test")
	}
}

func buildSub(t *testing.T, f timing.File) ci.Plan {
	t.Helper()
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestBig", "TestTiny"}}), CutTests: true, Subtests: true, Times: f, Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func fakeStream(p ci.Plan, shard int, skip string) []byte {
	var b strings.Builder
	ev := func(test string, secs float64) {
		fmt.Fprintf(&b, `{"Action":"pass","Package":"m/p","Test":%q,"Elapsed":%v}`+"\n", test, secs)
	}
	var total float64
	var held bool
	for _, u := range p.Shards[shard].Units {
		switch sub, ok := strings.CutPrefix(u, "m/p TestBig/"); {
		case ok && sub != "" && sub != skip:
			ev("TestBig/"+sub, 10)
			total += 10
			held = true
		case ok && sub == "":
			held = true
		case u == "m/p TestTiny":
			ev("TestTiny", 0.01)
		}
	}
	if held {
		ev("TestBig", total+0.1)
	}
	b.WriteString(`{"Action":"pass","Package":"m/p","Elapsed":1}` + "\n")
	return []byte(b.String())
}

func TestAVanishedSubtestStopsBeingPlannedAfterTwoRuns(t *testing.T) {
	ms := map[string]int64{"m/p TestBig": 60000, "m/p TestTiny": 10, "m/p TestBig/": 100}
	for _, s := range []string{"a", "b", "c", "d", "e", "f"} {
		ms["m/p TestBig/"+s] = 10000
	}
	cur := times(t, ms)
	for round := 1; round <= 3; round++ {
		p := buildSub(t, cur)
		frozen := p.Subtests["m/p"]["TestBig"]
		if want := round < 3; slices.Contains(frozen, "f") != want {
			t.Fatalf("round %d froze %v", round, frozen)
		}
		data, err := p.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		files := []timing.File{cur}
		var records []ci.Record
		for i := range p.Shards {
			stream := fakeStream(p, i, "f")
			st, err := ci.ReadStream(stream)
			if err != nil {
				t.Fatal(err)
			}
			f, err := st.ShardTimes(p, i, time.Unix(int64(1000*round), 0).UTC(), true, 10*time.Second, nil, ci.Host{})
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
			records = append(records, ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: p.Task, Shard: i, Of: len(p.Shards), Identity: p.Identity,
				Passed: true, Packages: st.Packages, Tests: st.Tests, Subtests: st.PlannedSubtests(p)})
		}
		if v := ci.Check(p, ci.ID(data), records); !v.Complete || (round < 3 && len(v.Gone) != 1) {
			t.Fatalf("round %d: complete %v problems %v gone %v", round, v.Complete, v.Problems, v.Gone)
		}
		merged, err := timing.MergeFiles(files...)
		if err != nil {
			t.Fatal(err)
		}
		cur = merged
	}
}

func parallelStream() []byte {
	var b strings.Builder
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	ev := func(action, test string, secs float64, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":"m/p","Test":%q`, at(secs), action, test)
		if elapsed > 0 {
			fmt.Fprintf(&b, `,"Elapsed":%v`, elapsed)
		}
		b.WriteString("}\n")
	}
	ev("run", "TestPar", 0, 0)
	for _, s := range []string{"a", "b", "c1", "c2", "c3", "c4"} {
		ev("run", "TestPar/"+s, 0.5, 0)
		ev("pause", "TestPar/"+s, 0.5, 0)
	}
	for _, s := range []string{"a", "b", "c1", "c2", "c3", "c4"} {
		ev("cont", "TestPar/"+s, 1, 0)
	}
	ev("pass", "TestPar/b", 2, 1.5)
	for _, s := range []string{"a", "c1", "c2", "c3", "c4"} {
		ev("pass", "TestPar/"+s, 3, 2.5)
	}
	ev("pass", "TestPar", 6, 6)
	b.WriteString(`{"Action":"pass","Package":"m/p","Elapsed":6}` + "\n")
	return []byte(b.String())
}

func TestParallelSubtestsAreTimedByTheirActiveIntervals(t *testing.T) {
	st, err := ci.ReadStream(parallelStream())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ci.Subtest{}
	for _, r := range st.Subtests["m/p"] {
		got[r.Name] = r
	}
	if a := got["TestPar/a"]; a.ElapsedMS != 2500 || a.ActiveMS != 2000 {
		t.Fatalf("elapsed and active of a paused subtest: %+v", a)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestPar"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 6*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for unit, ms := range map[string]int64{"m/p TestPar/b": 227, "m/p TestPar/a": 454, "m/p TestPar/c4": 454, "m/p TestPar/": 500} {
		d, ok := f.Predict(unit)
		if !ok || d.Milliseconds() != ms {
			t.Errorf("%s: %v %v, want %dms", unit, d, ok, ms)
		}
	}
}

func TestAParentThatWaitsForParallelSubtestsIsTimedByTheirWall(t *testing.T) {
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	var b strings.Builder
	line := func(action, test string, secs, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":"m/p","Test":%q,"Elapsed":%v}`+"\n", at(secs), action, test, elapsed)
	}
	line("run", "TestPar", 0, 0)
	for _, s := range []string{"a", "b"} {
		line("run", "TestPar/"+s, 0.1, 0)
		line("pause", "TestPar/"+s, 0.1, 0)
	}
	for _, s := range []string{"a", "b"} {
		line("cont", "TestPar/"+s, 0.4, 0)
		line("pass", "TestPar/"+s, 10, 9.9)
	}
	line("pass", "TestPar", 10, 0.3)
	st, err := ci.ReadStream([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestPar"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 10*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for unit, ms := range map[string]int64{"m/p TestPar": 10000, "m/p TestPar/a": 4950, "m/p TestPar/": 100} {
		d, ok := f.Predict(unit)
		if !ok || d.Milliseconds() != ms {
			t.Errorf("%s: %v %v, want %dms", unit, d, ok, ms)
		}
	}
}

func TestARepeatedStreamDoesNotCountASubtestTwiceInItsShare(t *testing.T) {
	one := parallelStream()
	st, err := ci.ReadStream(append(slices.Clone(one), one...))
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestPar"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 12*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := f.Predict("m/p TestPar/a"); !ok || d.Milliseconds() != 454 {
		t.Fatalf("a subtest listed twice: %v %v, want 454ms", d, ok)
	}
}

func TestAParallelParentIsTimedFromWhenItResumes(t *testing.T) {
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	var b strings.Builder
	line := func(action, test string, secs, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":"m/p","Test":%q,"Elapsed":%v}`+"\n", at(secs), action, test, elapsed)
	}
	line("run", "TestPar", 0, 0)
	line("pause", "TestPar", 0, 0)
	line("cont", "TestPar", 4, 0)
	line("run", "TestPar/a", 4.5, 0)
	line("pause", "TestPar/a", 4.5, 0)
	line("cont", "TestPar/a", 5, 0)
	line("pass", "TestPar/a", 10, 5)
	line("pass", "TestPar", 10, 6)
	st, err := ci.ReadStream([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestPar"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 10*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for unit, ms := range map[string]int64{"m/p TestPar": 6000, "m/p TestPar/a": 5000, "m/p TestPar/": 500} {
		d, ok := f.Predict(unit)
		if !ok || d.Milliseconds() != ms {
			t.Errorf("%s: %v %v, want %dms", unit, d, ok, ms)
		}
	}
}

func TestSequentialSubtestsKeepTheirElapsedTimeWithinGosResolution(t *testing.T) {
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	var b strings.Builder
	line := func(action, test string, secs, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":"m/p","Test":%q,"Elapsed":%v}`+"\n", at(secs), action, test, elapsed)
	}
	line("run", "TestSeq", 0, 0)
	line("run", "TestSeq/a", 0.2, 0)
	line("pass", "TestSeq/a", 3.205, 3)
	line("run", "TestSeq/b", 3.3, 0)
	line("pass", "TestSeq/b", 6.304, 3)
	line("pass", "TestSeq", 6.4, 6.4)
	st, err := ci.ReadStream([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestSeq"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 7*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range []string{"m/p TestSeq/a", "m/p TestSeq/b"} {
		d, ok := f.Predict(unit)
		if !ok || d < 2990*time.Millisecond || d > 3010*time.Millisecond {
			t.Errorf("%s: %v %v, want 3s within 10ms", unit, d, ok)
		}
	}
}

func renamedRecords(t *testing.T) (p ci.Plan, id string, records []ci.Record, holder, other int) {
	t.Helper()
	p, id = subtestPlan(t)
	holder, other = -1, -1
	for i := range p.Shards {
		switch subs := shardSubs(p, i); {
		case slices.Contains(p.Shards[i].Units, "m/p TestBig/"):
			holder = i
			records = append(records, recordFor(p, id, i, "new_a", "new_b"))
		default:
			if other < 0 && len(subs) > 0 {
				other = i
			}
			records = append(records, recordFor(p, id, i))
		}
	}
	if holder < 0 || other < 0 {
		t.Fatalf("shards %v", p.Shards)
	}
	for i, r := range records {
		for unit, names := range ci.Vanished(p, i, r) {
			for _, n := range names {
				records[i].Gone = append(records[i].Gone, unit+"/"+n)
			}
		}
	}
	if len(records[other].Gone) != len(shardSubs(p, other)) || len(records[holder].Gone) != 0 {
		t.Fatalf("vanished: holder %v, other %v", records[holder].Gone, records[other].Gone)
	}
	return p, id, records, holder, other
}

func TestCheckAcceptsRenamedSubtestsOnlyWithProofThatTheyAreGone(t *testing.T) {
	p, id, records, _, _ := renamedRecords(t)
	if v := ci.Check(p, id, records); !v.OK() || len(v.Gone) != 6 {
		t.Fatalf("every planned subtest renamed, each confirmed: complete %v problems %v gone %v", v.Complete, v.Problems, v.Gone)
	}
	for name, spoil := range map[string]func(records []ci.Record, p ci.Plan, holder, other int){
		"no run of the whole test confirmed it": func(r []ci.Record, _ ci.Plan, _, other int) { r[other].Gone = nil },
		"one name is not confirmed":             func(r []ci.Record, _ ci.Plan, _, other int) { r[other].Gone = r[other].Gone[1:] },
		"the names confirmed are of another test": func(r []ci.Record, _ ci.Plan, _, other int) {
			for i := range r[other].Gone {
				r[other].Gone[i] = "m/p TestTiny/x"
			}
		},
		"the shard failed":                  func(r []ci.Record, _ ci.Plan, _, other int) { r[other].Passed = false },
		"the shard of the remainder failed": func(r []ci.Record, _ ci.Plan, holder, _ int) { r[holder].Passed = false },
		"the test never ended in it":        func(r []ci.Record, _ ci.Plan, holder, _ int) { r[holder].Tests = map[string][]ci.Result{} },
		"a planned name ran in another shard": func(r []ci.Record, p ci.Plan, holder, other int) {
			r[holder].Subtests["m/p"] = append(r[holder].Subtests["m/p"], ci.Subtest{Name: "TestBig/" + shardSubs(p, other)[0], Result: "pass"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, id, records, holder, other := renamedRecords(t)
			spoil(records, p, holder, other)
			if v := ci.Check(p, id, records); v.OK() {
				t.Fatalf("the check passes: gone %v", v.Gone)
			}
		})
	}
	t.Run("the shard of the remainder is missing", func(t *testing.T) {
		p, id, records, holder, _ := renamedRecords(t)
		if v := ci.Check(p, id, slices.Delete(records, holder, holder+1)); v.OK() {
			t.Fatal("the check passes")
		}
	})
}

func TestARunOfTheWholeTestConfirmsOnlyNamesItDoesNotShow(t *testing.T) {
	p, _ := subtestPlan(t)
	stream := func(result string, subs ...string) ci.Stream {
		t.Helper()
		var b strings.Builder
		b.WriteString(`{"Time":"2026-12-17T01:00:00Z","Action":"run","Package":"m/p","Test":"TestBig"}` + "\n")
		for _, s := range subs {
			b.WriteString(`{"Time":"2026-12-17T01:00:00Z","Action":"run","Package":"m/p","Test":"TestBig/` + s + `"}` + "\n" + `{"Time":"2026-12-17T01:00:01Z","Action":"pass","Package":"m/p","Test":"TestBig/` + s + `","Elapsed":1}` + "\n")
		}
		b.WriteString(`{"Action":"` + result + `","Package":"m/p","Test":"TestBig","Elapsed":1}` + "\n" + `{"Action":"` + result + `","Package":"m/p","Elapsed":1}` + "\n")
		s, err := ci.ReadStream([]byte(b.String()))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got, ok := stream("pass", "new").Confirm(p, "m/p", "TestBig", []string{"a", "b"}); !ok || !slices.Equal(got, []string{"m/p TestBig/a", "m/p TestBig/b"}) {
		t.Fatalf("got %v, %v, want both names confirmed", got, ok)
	}
	for name, s := range map[string]ci.Stream{
		"the name exists, so the shard's -run pattern was wrong": stream("pass", "new", "b"),
		"only a subtest below it shows":                          stream("pass", "b/deeper"),
		"the whole test fails":                                   stream("fail", "new"),
		"the whole test was skipped":                             stream("skip"),
		"nothing ran":                                            {},
	} {
		if got, ok := s.Confirm(p, "m/p", "TestBig", []string{"a", "b"}); ok {
			t.Errorf("%s, yet %v are confirmed as gone", name, got)
		}
	}
}
