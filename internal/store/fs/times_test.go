package fs_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/store/fs"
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
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/a": time.Second}, nil, samples...); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/b": time.Second}, nil); err != nil {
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

func TestLayoutIsKeptAcrossMergesUntilANewOneIsGiven(t *testing.T) {
	ts := fs.Times{Root: t.TempDir()}
	if got := ts.Layout("test", "gotest"); got != nil {
		t.Fatalf("layout %q with nothing recorded", got)
	}
	first := [][]string{{"m/a TestA", "m/b"}, {"m/a TestB"}}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/b": time.Second}, first); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/c": time.Second}, nil); err != nil {
		t.Fatal(err)
	}
	if got := ts.Layout("test", "gotest"); !reflect.DeepEqual(got, first) {
		t.Fatalf("layout %q, want %q kept by a merge without one", got, first)
	}
	second := [][]string{{"m/a", "m/b", "m/c"}}
	if _, err := ts.Merge("test", "gotest", nil, second); err != nil {
		t.Fatal(err)
	}
	if got := ts.Layout("test", "gotest"); !reflect.DeepEqual(got, second) {
		t.Fatalf("layout %q, want %q", got, second)
	}
	if got := ts.Layout("test", "other"); got != nil {
		t.Fatalf("another splitter read layout %q", got)
	}
}
