package timing

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNoCutSurvivesMergeWriteReadAndLaterRuns(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	marked := File{Schema: Schema, Keep: DefaultKeep, Plans: 2, Units: map[string]Unit{"m/p TestBig": {Seen: 2, NoCut: true}}}
	later := File{Schema: Schema, Keep: DefaultKeep, Plans: 3}
	if err := later.Record(Run{Gen: 3, At: at, Units: []Result{{Unit: "m/p TestBig", Milliseconds: 500, Pass: true}}}); err != nil {
		t.Fatal(err)
	}
	merged, err := MergeFiles(later, marked)
	if err != nil {
		t.Fatal(err)
	}
	if !merged.Units["m/p TestBig"].NoCut || len(merged.Units["m/p TestBig"].Samples) != 1 {
		t.Fatalf("the merge left %+v", merged.Units["m/p TestBig"])
	}
	path := filepath.Join(t.TempDir(), "times.json")
	if err := Write(path, merged); err != nil {
		t.Fatal(err)
	}
	read, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !read.Units["m/p TestBig"].NoCut {
		t.Fatalf("the file lost nocut: %+v", read.Units["m/p TestBig"])
	}
	if err := read.Record(Run{Gen: 4, At: at.Add(time.Hour), Units: []Result{{Unit: "m/p TestBig", Milliseconds: 400, Pass: true}}}); err != nil {
		t.Fatal(err)
	}
	if !read.Units["m/p TestBig"].NoCut {
		t.Fatal("a later run cleared nocut")
	}
}

func TestNoCutOnAUnitWithoutSamplesIsKept(t *testing.T) {
	f := File{Schema: Schema, Keep: DefaultKeep, Units: map[string]Unit{"m/p TestBig": {NoCut: true}}}
	path := filepath.Join(t.TempDir(), "times.json")
	if err := Write(path, f); err != nil {
		t.Fatal(err)
	}
	read, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if !read.Units["m/p TestBig"].NoCut {
		t.Fatalf("a unit that only carries nocut was dropped: %+v", read.Units)
	}
}

func TestPruneKeepsAUnitMarkedNoCut(t *testing.T) {
	f := File{Schema: Schema, Keep: DefaultKeep, Plans: 10, Units: map[string]Unit{
		"m/p TestBig": {Seen: 1, NoCut: true},
		"m/p TestOld": {Seen: 1},
	}}
	if gone := f.Prune(2); len(gone) != 1 || gone[0] != "m/p TestOld" {
		t.Fatalf("pruned %v", gone)
	}
	if _, ok := f.Units["m/p TestBig"]; !ok {
		t.Fatal("the nocut unit was pruned")
	}
}
