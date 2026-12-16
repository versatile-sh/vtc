package ci_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

func startupStream() []byte {
	var b strings.Builder
	at := func(secs float64) string {
		return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(secs * float64(time.Second))).Format(time.RFC3339Nano)
	}
	line := func(action, pkg, test string, secs, elapsed float64) {
		fmt.Fprintf(&b, `{"Time":%q,"Action":%q,"Package":%q`, at(secs), action, pkg)
		if test != "" {
			fmt.Fprintf(&b, `,"Test":%q`, test)
		}
		if elapsed > 0 {
			fmt.Fprintf(&b, `,"Elapsed":%v`, elapsed)
		}
		b.WriteString("}\n")
	}
	line("start", "m/a", "", 10, 0)
	line("run", "m/a", "TestA", 10, 0)
	line("pass", "m/a", "TestA", 40, 30)
	line("pass", "m/a", "", 40, 30)
	line("start", "m/b", "", 40, 0)
	line("run", "m/b", "TestB", 40, 0)
	line("pass", "m/b", "TestB", 100, 60)
	line("pass", "m/b", "", 100, 60)
	return []byte(b.String())
}

func overheadPlan(t *testing.T, single bool, tf timing.File) ci.Plan {
	t.Helper()
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/a", "m/b", "m/c", "m/d"},
		Declared: decl(map[string][]string{"m/a": {"TestA"}, "m/b": {"TestB"}, "m/c": {"TestC"}, "m/d": {"TestD"}}), Single: single, Times: tf, Shards: 2})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func overheadTimes(t *testing.T) timing.File {
	t.Helper()
	f := times(t, map[string]int64{"m/a": 30000, "m/b": 60000, "m/c": 30000, "m/d": 60000})
	at := time.Unix(100, 0).UTC()
	f.Overhead = []timing.Sample{{Milliseconds: 5000, At: at, Pass: true}}
	f.Startup = []timing.Sample{{Milliseconds: 20000, At: at, Pass: true}}
	return f
}

func TestASingleProcessShardRecordsItsStartupFromTheEventsAndNoPerPackageOverhead(t *testing.T) {
	st, err := ci.ReadStream(startupStream())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(200, 0).UTC()
	single := overheadPlan(t, true, overheadTimes(t))
	f, err := st.ShardTimes(single, 0, at, false, 120*time.Second, []ci.LaneRun{{Units: []string{"m/a", "m/b"}, WallMS: 120000}}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Startup) != 1 || f.Startup[0].Milliseconds != 30000 {
		t.Errorf("startup samples %+v, want one of 30000ms (wall 120s, events from 10s to 100s)", f.Startup)
	}
	if len(f.Overhead) != 0 {
		t.Errorf("a single-process shard recorded a per-package overhead %+v", f.Overhead)
	}
	if d, ok := f.StartupCost(); !ok || d != 30*time.Second {
		t.Errorf("startup cost %v %v", d, ok)
	}
	perPackage := overheadPlan(t, false, overheadTimes(t))
	g, err := st.ShardTimes(perPackage, 0, at, false, 120*time.Second, []ci.LaneRun{{Units: []string{"m/a", "m/b"}, WallMS: 120000}}, ci.Host{})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Startup) != 0 || len(g.Overhead) != 1 {
		t.Errorf("a per-package shard recorded startup %+v and overhead %+v, want overhead only", g.Startup, g.Overhead)
	}
}

func TestASingleProcessPlanChargesTheStartupOncePerShardAndAPerPackagePlanChargesEachPackage(t *testing.T) {
	single := overheadPlan(t, true, overheadTimes(t))
	if !single.Single || single.OverheadMS != 0 || single.StartupMS != 20000 {
		t.Fatalf("single plan: single %v overhead %d startup %d", single.Single, single.OverheadMS, single.StartupMS)
	}
	for _, s := range single.Shards {
		var sum int64
		for _, u := range s.Units {
			sum += single.EstimatesMS[u]
		}
		if len(s.Units) > 0 && s.EstimateMS != sum+single.StartupMS {
			t.Errorf("shard %d: estimate %dms, want its units %dms plus the startup %dms", s.Index, s.EstimateMS, sum, single.StartupMS)
		}
	}
	if single.IdealMS < single.StartupMS {
		t.Errorf("ideal %dms leaves out the startup %dms", single.IdealMS, single.StartupMS)
	}
	per := overheadPlan(t, false, overheadTimes(t))
	if per.Single || per.OverheadMS != 5000 || per.StartupMS != 0 {
		t.Fatalf("per-package plan: single %v overhead %d startup %d", per.Single, per.OverheadMS, per.StartupMS)
	}
	pinned, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{"m/a"}, Declared: decl(map[string][]string{"m/a": {"TestA"}}),
		Single: true, Overhead: 7 * time.Second, Times: overheadTimes(t), Shards: 1})
	if err != nil {
		t.Fatal(err)
	}
	if pinned.OverheadMS != 7000 {
		t.Errorf("a pinned overhead gave %dms for a single-process plan, want 7000", pinned.OverheadMS)
	}
}
