package timing

import (
	"path/filepath"
	"testing"
	"time"
)

func TestStartupSamplesMergeRoundTripAndAnOldFileWithoutThemStillReads(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	a := File{Schema: Schema, Keep: DefaultKeep, Startup: []Sample{{Milliseconds: 10000, At: at, Pass: true}}}
	b := File{Schema: Schema, Keep: DefaultKeep, Startup: []Sample{{Milliseconds: 30000, At: at.Add(time.Second), Pass: true}}}
	merged, err := MergeFiles(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := merged.StartupCost(); !ok || d != 30*time.Second {
		t.Fatalf("startup cost %v %v, want the p75 of two samples, 30s", d, ok)
	}
	path := filepath.Join(t.TempDir(), "times.json")
	if err := Write(path, merged); err != nil {
		t.Fatal(err)
	}
	read, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Startup) != 2 {
		t.Fatalf("the file kept %d startup samples", len(read.Startup))
	}
	old := File{Schema: Schema, Keep: DefaultKeep, Overhead: []Sample{{Milliseconds: 33000, At: at, Pass: true}}}
	if err := Write(path, old); err != nil {
		t.Fatal(err)
	}
	back, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := back.StartupCost(); ok {
		t.Error("a file without startup samples reports one")
	}
	if d, ok := back.PackageOverhead(); !ok || d != 33*time.Second {
		t.Errorf("the old overhead reads %v %v", d, ok)
	}
}
