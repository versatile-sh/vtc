package app

import (
	"slices"
	"testing"

	"github.com/versatile-sh/shinsoku/runrec"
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
