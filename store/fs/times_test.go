package fs_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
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

func TestAReplayHoldsOnlyForItsDefinitionAndTreeAndSurvivesUnitMerges(t *testing.T) {
	ts := fs.Times{Root: t.TempDir()}
	if got := ts.Replayed("test", "gotest", "def", "tree"); len(got.Units) != 0 || got.All {
		t.Fatalf("replayed %+v with nothing recorded", got)
	}
	rep := port.Replayed{Units: []string{"m/b", "m/a"}, All: true}
	if _, err := ts.Replay("test", "gotest", "def", "tree", rep); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Merge("test", "gotest", map[string]time.Duration{"m/a": time.Second}, nil); err != nil {
		t.Fatal(err)
	}
	if got := ts.Replayed("test", "gotest", "def", "tree"); !reflect.DeepEqual(got, port.Replayed{Units: []string{"m/a", "m/b"}, All: true}) {
		t.Fatalf("replayed %+v, want both packages and all after a merge of times", got)
	}
	for name, at := range map[string][2]string{"another definition": {"def2", "tree"}, "another tree": {"def", "tree2"}, "no tree": {"def", ""}} {
		if got := ts.Replayed("test", "gotest", at[0], at[1]); len(got.Units) != 0 || got.All {
			t.Fatalf("%s: replayed %+v, want none", name, got)
		}
	}
}
