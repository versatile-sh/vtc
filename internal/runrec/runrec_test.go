package runrec_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const planted = "pl4nted-s3cret-value"

func input() runrec.Input {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	rep := schema.Report{
		Schema: schema.Version, Tool: "vtc", Version: "0.1.0", Name: "20261208T100000Z-abc1234-parallel", Gate: "check",
		Git: &schema.Git{Head: "abc1234", Tree: "t1", Dirty: true}, Mode: schema.ModeParallel, HostCPUs: 8, Start: start, WallMS: 4_000, Status: schema.StatusFailed,
		Steps: []schema.StepRun{
			{ID: "test#1", SplitOf: "test", Splitter: "gotest", Status: schema.StatusFailed, ExitCode: 1, WallMS: 3_000, UserCPUMS: 2_000, SystemCPUMS: 500, PeakRSSKiB: 90_000,
				Run: []string{"sh", "-c", "export TOKEN=" + planted + " && go test ./..."}, Reason: "sh -c curl -H 'Authorization: " + planted + "'",
				Whole: []string{"go", "test", "-args", planted}, Log: "steps/" + planted + ".log", Results: "steps/test#1.json"},
			{ID: "lint", Status: schema.StatusUnaffected, ExitCode: schema.NoExit, Run: []string{"echo", planted}},
		},
	}
	results := map[string]port.ShardResults{"test#1": {
		Times: map[string]time.Duration{"m/a": 1500 * time.Millisecond, "m/a TestSlow": 1200 * time.Millisecond, "m/a TestSlow/case": time.Second, "m/b": 5 * time.Millisecond, "m/b TestFast": time.Millisecond},
		Tests: []port.TestResult{
			{Name: "m/a.TestSlow", Result: "fail", Package: "m/a"},
			{Name: "m/a.TestSlow/case", Result: "fail", Package: "m/a"},
			{Name: "m/b.TestFast", Result: "pass", Package: "m/b"},
		},
		Packages: []port.TestResult{{Name: "m/a", Result: "fail", Package: "m/a"}, {Name: "m/b", Result: "pass", Package: "m/b", Cached: true}},
	}}
	return runrec.Input{ID: rep.Name, Kind: runrec.KindRun, Report: rep, Results: results, Branch: "feat/x",
		Before: map[string]map[string]time.Duration{"test": {"m/b": 800 * time.Millisecond, "m/b TestFast": 700 * time.Millisecond}}}
}

func TestBuildHoldsNoCommandReasonLogOrEnvironment(t *testing.T) {
	data, err := json.Marshal(runrec.Build(input()))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), planted) {
		t.Fatalf("the run record holds a command, reason or log path:\n%s", data)
	}
}

func TestBuildKeepsStepsTopLevelTestsAndTheirOutcomes(t *testing.T) {
	r := runrec.Build(input())
	if r.Schema != runrec.Schema || r.Kind != runrec.KindRun || r.Git.Commit != "abc1234" || r.Git.Branch != "feat/x" || !r.Git.Dirty || r.Git.Tree != "t1" {
		t.Fatalf("header %+v", r)
	}
	if !r.End.Equal(r.Start.Add(4*time.Second)) || r.CPUMS != 2_500 || r.PeakRSSKiB != 90_000 || r.Status != "failed" {
		t.Fatalf("totals: end %v cpu %d rss %d status %s", r.End, r.CPUMS, r.PeakRSSKiB, r.Status)
	}
	if len(r.Steps) != 2 || r.Steps[0].CPUMS != 2_500 || r.Steps[0].SplitOf != "test" || r.Steps[1].Status != "unaffected" {
		t.Fatalf("steps %+v", r.Steps)
	}
	var names []string
	for _, u := range r.Tests {
		names = append(names, u.Name+":"+u.Outcome)
	}
	if !slices.Equal(names, []string{"m/a.TestSlow:fail", "m/b.TestFast:pass"}) || r.Tests[0].MS != 1_200 {
		t.Fatalf("tests %+v: want the top-level tests, slowest first, subtests left out", r.Tests)
	}
	if len(r.Packages) != 2 || r.Packages[0].Name != "m/a" || r.Packages[0].Outcome != "fail" || r.Packages[0].MS != 1_500 {
		t.Fatalf("packages %+v", r.Packages)
	}
}

func TestBuildCountsCacheHitsAndTheTimeTheySaved(t *testing.T) {
	r := runrec.Build(input())
	want := runrec.Cache{Units: 2, Hits: 1, Misses: 1, HitRate: 0.5, SavedMS: 800, Unaffected: 1}
	if r.Cache != want {
		t.Fatalf("cache %+v, want %+v", r.Cache, want)
	}
	for _, u := range r.Packages {
		if u.Name == "m/b" && (!u.Cached || u.SavedMS != 800) {
			t.Fatalf("cached package %+v: want its time recorded before the run as saved", u)
		}
	}
	for _, u := range r.Tests {
		if u.Name == "m/b.TestFast" && (!u.Cached || u.SavedMS != 700) {
			t.Fatalf("test of a cached package %+v", u)
		}
	}
}

func TestBuildLabelsTheTestsAShardReranAlone(t *testing.T) {
	in := input()
	in.Kind, in.Shard = runrec.KindShard, &runrec.ShardOf{Index: 1, Of: 3}
	in.Flaky = &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/a", Name: "TestSlow", Label: flaky.LabelFlaky, Reason: planted, Passed: 1, Failed: 1, Runs: 2}}}
	r := runrec.Build(in)
	if len(r.Flaky) != 1 || r.Flaky[0].Name != "m/a.TestSlow" || r.Flaky[0].Label != flaky.LabelFlaky || r.Flaky[0].Passed != 1 {
		t.Fatalf("flaky %+v", r.Flaky)
	}
	if r.Tests[0].Retries != 2 || r.Tests[0].Flaky != flaky.LabelFlaky || r.Shard.Of != 3 {
		t.Fatalf("test %+v shard %+v", r.Tests[0], r.Shard)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), planted) {
		t.Fatalf("the reason of a rerun reached the record:\n%s", data)
	}
}

func TestBuildLabelsTheTestsThatPassedOnlyWithoutExtraPackages(t *testing.T) {
	in := input()
	got := in.Results["test#1"]
	got.Flaky = []port.TestResult{{Name: "m/b.TestFast", Package: "m/b", Result: "flaky"}}
	in.Results["test#1"] = got
	r := runrec.Build(in)
	if len(r.Flaky) != 1 || r.Flaky[0] != (runrec.Flaky{Name: "m/b.TestFast", Package: "m/b", Label: flaky.LabelFlaky, Passed: 1}) {
		t.Fatalf("flaky %+v", r.Flaky)
	}
	i := slices.IndexFunc(r.Tests, func(u runrec.Unit) bool { return u.Name == "m/b.TestFast" })
	if i < 0 || r.Tests[i].Outcome != "pass" || r.Tests[i].Retries != 1 || r.Tests[i].Flaky != flaky.LabelFlaky {
		t.Fatalf("tests %+v, want the test passed and labelled", r.Tests)
	}
}

func TestBuildKeepsWhatTheEngineCut(t *testing.T) {
	in := input()
	if r := runrec.Build(in); r.Steps[0].Way != nil {
		t.Fatalf("way %+v of a step that cut nothing", r.Steps[0].Way)
	}
	got := in.Results["test#1"]
	got.Way = &port.Way{Plain: 7 * time.Second, Expected: 3 * time.Second, Took: 4 * time.Second, Cut: []port.CutPackage{{Name: "m/a", Processes: 3, Recorded: 6 * time.Second}}}
	in.Results["test#1"] = got
	if w := runrec.Build(in).Steps[0].Way; w == nil || w.PlainMS != 7000 || w.ExpectedMS != 3000 || w.TookMS != 4000 || len(w.Cut) != 1 || w.Cut["m/a"] != 3 {
		t.Fatalf("way %+v", w)
	}
}

func TestWriteKeepsTheNewestRecordsAndNothingElse(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"20261201T000000Z-a-parallel", "20261202T000000Z-b-parallel"} {
		if err := os.MkdirAll(filepath.Join(root, name, "steps"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "report.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := runrec.Write(root, runrec.Record{Schema: runrec.Schema, ID: name}, 10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runrec.Write(root, runrec.Record{Schema: runrec.Schema, ID: "20261203T000000Z-c-shard0-test"}, 10); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "20261201T000000Z-a-parallel", runrec.File+".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runrec.Write(root, runrec.Record{Schema: runrec.Schema, ID: "20261204T000000Z-d-shard0-test"}, 2); err != nil {
		t.Fatal(err)
	}
	if got := runrec.List(root); !slices.Equal(got, []string{"20261203T000000Z-c-shard0-test", "20261204T000000Z-d-shard0-test"}) {
		t.Fatalf("records kept %v, want the newest 2", got)
	}
	for _, name := range []string{"20261201T000000Z-a-parallel", "20261202T000000Z-b-parallel"} {
		if _, err := os.Stat(filepath.Join(root, name, "report.json")); err != nil {
			t.Fatalf("pruning removed the report of %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "20261201T000000Z-a-parallel", runrec.File+".tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a temporary record outlived its pruned record: %v", err)
	}
	if r, err := runrec.Load(root, "20261204T000000Z-d-shard0-test"); err != nil || r.ID != "20261204T000000Z-d-shard0-test" {
		t.Fatalf("load %+v %v", r, err)
	}
	if _, err := runrec.Load(root, "20261201T000000Z-a-parallel"); !errors.Is(err, runrec.ErrNotFound) {
		t.Fatalf("a pruned record: %v", err)
	}
}

func TestWriteToleratesARecordItCannotPrune(t *testing.T) {
	root := t.TempDir()
	stuck := filepath.Join(root, "20261201T000000Z-a-parallel", runrec.File, "held")
	if err := os.MkdirAll(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runrec.Write(root, runrec.Record{Schema: runrec.Schema, ID: "20261202T000000Z-b-parallel"}, 1); err != nil {
		t.Fatalf("a record that cannot be pruned failed the write: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "20261202T000000Z-b-parallel", runrec.File)); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRefusesAnotherSchema(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "20261201T000000Z-r-parallel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "20261201T000000Z-r-parallel", runrec.File), []byte(`{"schema":"vtc.run/9"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runrec.Load(root, "20261201T000000Z-r-parallel"); err == nil || !strings.Contains(err.Error(), "vtc.run/9") {
		t.Fatalf("another schema: %v", err)
	}
}

func TestLoadReadsARecordOfTheFormerSchemaAsTheCurrentOne(t *testing.T) {
	root := t.TempDir()
	id := "20261201T000000Z-r-parallel"
	if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, id, runrec.File), []byte(`{"schema":"shinsoku.run/1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := runrec.Load(root, id)
	if err != nil || rec.Schema != runrec.Schema {
		t.Fatalf("a record of the former schema: %+v, %v", rec, err)
	}
}

func TestAFailedWriteLeavesNoTemporaryFile(t *testing.T) {
	root := t.TempDir()
	id := "20261201T000000Z-a-parallel"
	if err := os.MkdirAll(filepath.Join(root, id, runrec.File, "held"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runrec.Write(root, runrec.Record{Schema: runrec.Schema, ID: id}, 10); err == nil {
		t.Fatal("a record written over a folder reported success")
	}
	if _, err := os.Stat(filepath.Join(root, id, runrec.File+".tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the failed write left %s.tmp: %v", runrec.File, err)
	}
}

func TestOnlyARunNameReachesTheDisk(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	outside := filepath.Join(filepath.Dir(root), "x")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, runrec.File), []byte(`{"schema":"vtc.run/1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../x", "../../x", "/etc", "20261201T000000Z-a/../../x", "20261201T000000Z-A-parallel", ".", ""} {
		if runrec.ValidName(name) {
			t.Errorf("%q passed as a run name", name)
		}
		if _, err := runrec.Load(root, name); !errors.Is(err, runrec.ErrNotFound) {
			t.Errorf("Load(%q) = %v, want ErrNotFound without reading it", name, err)
		}
	}
	for _, name := range []string{"20261208T101500Z-4f3a9c1-parallel", "20261208T101500Z-nogit-serial-reference-2", "20261208T101500Z-0123abc-shard3-unit"} {
		if !runrec.ValidName(name) {
			t.Errorf("%q refused", name)
		}
	}
}

func TestLoadOutcomeReadsInFullOnlyARecordWithAFailure(t *testing.T) {
	root := t.TempDir()
	names := map[string]func(r *runrec.Record){
		"20260101T000000Z-a-passed":  func(*runrec.Record) {},
		"20260101T000001Z-a-step":    func(r *runrec.Record) { r.Steps[0].Status = string(schema.StatusFailed) },
		"20260101T000002Z-a-late":    func(r *runrec.Record) { r.Steps[0].Status = string(schema.StatusTimedOut) },
		"20260101T000003Z-a-package": func(r *runrec.Record) { r.Packages[0].Outcome = "fail" },
		"20260101T000004Z-a-test":    func(r *runrec.Record) { r.Tests[0].Outcome = "fail" },
	}
	for name, change := range names {
		r := runrec.Record{Schema: runrec.Schema, ID: name, Kind: runrec.KindRun, Gate: "check", Steps: []runrec.Step{{ID: "test", Status: string(schema.StatusPassed)}},
			Packages: []runrec.Unit{{Name: "m/a", Outcome: "pass"}}, Tests: []runrec.Unit{{Name: "m/a.TestX", Outcome: "pass"}}}
		change(&r)
		if _, err := runrec.Write(root, r, runrec.DefaultKeep); err != nil {
			t.Fatal(err)
		}
		whole, err := runrec.Load(root, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := runrec.LoadOutcome(root, name)
		if err != nil || got.Gate != "check" || got.Kind != runrec.KindRun || got.Schema != runrec.Schema {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
		if failed := !strings.HasSuffix(name, "passed"); got.Failed != failed || failed && !reflect.DeepEqual(got.Record, whole) {
			t.Fatalf("%s: read %+v, the record is %+v", name, got, whole)
		}
	}
	cut := filepath.Join(root, "20260101T000000Z-a-passed", runrec.File)
	data, err := os.ReadFile(cut)
	if err != nil {
		t.Fatal(err)
	}
	for _, broken := range []string{string(data[:len(data)/2]), strings.Replace(string(data), runrec.Schema, "vtc.run/9", 1), "{}\n", ""} {
		if err := os.WriteFile(cut, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := runrec.LoadOutcome(root, "20260101T000000Z-a-passed"); err == nil {
			t.Fatalf("%q read as %+v, want the error Load gives", broken, got)
		}
	}
}
