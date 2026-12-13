package app

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/runrec"
)

func trendRecord(commit, tree string, dirty bool, tests ...runrec.Unit) runrec.Record {
	return runrec.Record{Schema: runrec.Schema, Kind: runrec.KindRun, Git: runrec.Git{Commit: commit, Tree: tree, Dirty: dirty}, Tests: tests}
}

func unit(name, outcome string, ms int64) runrec.Unit {
	return runrec.Unit{Name: name, Outcome: outcome, MS: ms}
}

func TestTrendsCallATestFlakyOnlyOnOneTreeOrOneCleanCommit(t *testing.T) {
	newestFirst := []runrec.Record{
		trendRecord("c1", "T", true, unit("m.TestSameTree", "pass", 1)),
		trendRecord("c1", "T", true, unit("m.TestSameTree", "fail", 1)),
		trendRecord("d1", "", true, unit("m.TestDirtyFixed", "pass", 1)),
		trendRecord("d1", "", true, unit("m.TestDirtyFixed", "fail", 1)),
		trendRecord("e1", "", false, unit("m.TestCleanCommit", "pass", 1)),
		trendRecord("e1", "", false, unit("m.TestCleanCommit", "fail", 1)),
		trendRecord("f1", "U", false, unit("m.TestOtherTrees", "pass", 1)),
		trendRecord("f2", "V", false, unit("m.TestOtherTrees", "fail", 1)),
	}
	shard := trendRecord("g1", "W", false)
	shard.Kind, shard.Flaky = runrec.KindShard, []runrec.Flaky{{Name: "m.TestRerun", Label: "flaky", Passed: 1, Failed: 1}}
	doc := trends(append(newestFirst, shard), 10)
	var got []string
	for _, f := range doc.Flaky {
		got = append(got, f.Name+" "+f.Source)
	}
	slices.Sort(got)
	want := []string{"m.TestCleanCommit runs", "m.TestRerun rerun flaky", "m.TestSameTree runs"}
	if !slices.Equal(got, want) {
		t.Fatalf("flaky %v, want %v: a dirty tree with no hash and two different trees never count", got, want)
	}
}

func TestTrendsRankTheSlowestTestsByTheirMedian(t *testing.T) {
	newestFirst := []runrec.Record{
		trendRecord("c", "T", false, unit("m.TestSpike", "pass", 900), unit("m.TestSteady", "pass", 300)),
		trendRecord("c", "T", false, unit("m.TestSpike", "pass", 10), unit("m.TestSteady", "pass", 310)),
		trendRecord("c", "T", false, unit("m.TestSpike", "pass", 20), unit("m.TestSteady", "pass", 290)),
	}
	doc := trends(newestFirst, 1)
	if doc.Runs != 3 || len(doc.Slowest) != 1 {
		t.Fatalf("doc %+v", doc)
	}
	s := doc.Slowest[0]
	if s.Name != "m.TestSteady" || s.MedianMS != 300 || s.MaxMS != 310 || s.LastMS != 300 || !slices.Equal(s.Series, []int64{290, 310, 300}) {
		t.Fatalf("slowest %+v: want the steady test, its series oldest first", s)
	}
}

func TestTrendsNeverCallATestFlakyAcrossPlatformsOrModes(t *testing.T) {
	linux, mac := trendRecord("c1", "T", false, unit("m.TestPlatform", "pass", 1)), trendRecord("c1", "T", false, unit("m.TestPlatform", "fail", 1))
	linux.OS, linux.Arch, mac.OS, mac.Arch = "linux", "amd64", "darwin", "arm64"
	serial, parallel := trendRecord("c2", "U", false, unit("m.TestMode", "pass", 1)), trendRecord("c2", "U", false, unit("m.TestMode", "fail", 1))
	serial.Mode, parallel.Mode = "serial", "parallel"
	shard, local := trendRecord("c3", "V", false, unit("m.TestKind", "pass", 1)), trendRecord("c3", "V", false, unit("m.TestKind", "fail", 1))
	shard.Kind = runrec.KindShard
	if doc := trends([]runrec.Record{linux, mac, serial, parallel, shard, local}, 10); len(doc.Flaky) != 0 {
		t.Fatalf("flaky %+v: a test that differs by OS, architecture, mode or kind of run is not flaky", doc.Flaky)
	}
}

func TestTrendsKeepTestsOfOneNameInTwoPackagesApart(t *testing.T) {
	a, b := unit("TestSame", "pass", 100), unit("TestSame", "fail", 300)
	a.Package, b.Package = "m/a", "m/b"
	doc := trends([]runrec.Record{trendRecord("c1", "T", false, a), trendRecord("c1", "T", false, b)}, 10)
	if len(doc.Flaky) != 0 {
		t.Fatalf("flaky %+v: a pass in one package and a fail in another are two tests", doc.Flaky)
	}
	if len(doc.Slowest) != 2 || doc.Slowest[0].Package != "m/b" || doc.Slowest[0].Runs != 1 {
		t.Fatalf("slowest %+v: want one series per package", doc.Slowest)
	}
}
