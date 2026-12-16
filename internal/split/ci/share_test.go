package ci_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func overlapStream() []byte {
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
	ev("run", "TestSerial", 0, 0)
	ev("pass", "TestSerial", 600, 600)
	for _, name := range []string{"TestA", "TestB", "TestC"} {
		ev("run", name, 600, 0)
		ev("pause", name, 600, 0)
	}
	for _, name := range []string{"TestA", "TestB", "TestC"} {
		ev("cont", name, 600, 0)
	}
	ev("pass", "TestA", 600+1800, 1800)
	ev("pass", "TestB", 600+2400, 2400)
	ev("pass", "TestC", 600+3000, 3000)
	fmt.Fprintf(&b, `{"Time":%q,"Action":"pass","Package":"m/p","Elapsed":3600}`+"\n", at(3600))
	return []byte(b.String())
}

func TestOverlappingParallelTopTestsAreTimedBySharesOfTheirGroupSpan(t *testing.T) {
	st, err := ci.ReadStream(overlapStream())
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestSerial", "TestA", "TestB", "TestC"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, time.Hour, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	const span = 3000.0
	const sum = 1800.0 + 2400.0 + 3000.0
	var total float64
	for unit, wall := range map[string]float64{"m/p TestA": 1800, "m/p TestB": 2400, "m/p TestC": 3000} {
		d, ok := f.Predict(unit)
		want := wall * span / sum
		if !ok || d.Seconds() < want-0.01 || d.Seconds() > want+0.01 {
			t.Errorf("%s: %v %v, want %.2fs", unit, d, ok, want)
		}
		total += d.Seconds()
	}
	if total < span-0.05 || total > span+0.05 {
		t.Errorf("the shares sum to %.2fs, want the span %.0fs", total, span)
	}
	if d, ok := f.Predict("m/p TestSerial"); !ok || d.Seconds() != 600 {
		t.Errorf("a serial test is timed %v %v, want its wall of 600s", d, ok)
	}
}

func TestParallelTopTestsThatDoNotOverlapKeepTheirWalls(t *testing.T) {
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
	for i, name := range []string{"TestA", "TestB"} {
		start := float64(i * 100)
		ev("run", name, start, 0)
		ev("pause", name, start, 0)
		ev("cont", name, start, 0)
		ev("pass", name, start+100, 100)
	}
	st, err := ci.ReadStream([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestA", "TestB"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, 200*time.Second, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range []string{"m/p TestA", "m/p TestB"} {
		if d, ok := f.Predict(unit); !ok || d.Seconds() != 100 {
			t.Errorf("%s: %v %v, want 100s", unit, d, ok)
		}
	}
}

func TestSharesOfOverlappingTestsLetThePlanCutThePackageByTest(t *testing.T) {
	st, err := ci.ReadStream(overlapStream())
	if err != nil {
		t.Fatal(err)
	}
	p := wholePlan(t, map[string][]string{"m/p": {"TestSerial", "TestA", "TestB", "TestC"}})
	f, err := st.ShardTimes(p, 0, time.Unix(200, 0).UTC(), true, time.Hour, nil, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestSerial", "TestA", "TestB", "TestC"}}), CutTests: true, Subtests: true,
		NoCut: []string{"TestA", "TestB", "TestC"}, Times: f, Shards: 4})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int]string{}
	for _, name := range []string{"TestA", "TestB", "TestC"} {
		i := shardOf(plan, "m/p "+name)
		if i < 0 {
			t.Fatalf("%s is in no shard of %v", name, plan.Shards)
		}
		if other, dup := seen[i]; dup {
			t.Errorf("%s and %s share shard %d", name, other, i)
		}
		seen[i] = name
	}
}
