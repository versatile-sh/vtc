package fs_test

import (
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/store/fs"
)

func TestOverheadIsTheP75OfTheLatestSamplesAndSurvivesUnitMerges(t *testing.T) {
	ts := fs.Times{Root: t.TempDir()}
	if _, ok := ts.Overhead("test", "gotest"); ok {
		t.Fatal("an overhead with no sample recorded")
	}
	var samples []time.Duration
	for i := 1; i <= 25; i++ {
		samples = append(samples, time.Duration(i)*10*time.Millisecond)
	}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/a": time.Second}, samples...); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/b": time.Second}); err != nil {
		t.Fatal(err)
	}
	got, ok := ts.Overhead("test", "gotest")
	if !ok || got != 200*time.Millisecond {
		t.Fatalf("overhead %s %v, want 200ms: the p75 of the latest %d samples, 60ms to 250ms", got, ok, fs.KeepOverhead)
	}
	units, err := ts.Load("test", "gotest")
	if err != nil || len(units) != 2 {
		t.Fatalf("units %v err %v, want both merges kept", units, err)
	}
	if _, ok := ts.Overhead("test", "other"); ok {
		t.Fatal("another splitter's samples were read")
	}
}
