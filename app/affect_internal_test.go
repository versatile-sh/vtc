package app

import (
	"maps"
	"slices"
	"testing"
)

func TestNarrowedTestsKeepOnlyStepsStillNarrowedAndTheirSelectedPackages(t *testing.T) {
	only := map[string][]string{"test": {"m/a", "m/b"}, "other": {"m/x"}}
	pending := map[string]map[string][]string{
		"test":    {"m/a": {"TestHit"}, "m/b": {}, "m/gone": {"TestGone"}},
		"trusted": {"m/a": {"TestHit"}},
	}
	got := narrowedTests(only, pending)
	want := map[string][]string{"m/a": {"TestHit"}, "m/b": {}}
	if len(got) != 1 || !maps.EqualFunc(got["test"], want, slices.Equal[[]string]) {
		t.Fatalf("tests of a narrowed step, cut to its packages; a step widened by trust keeps none: %v", got)
	}
	if narrowedTests(only, nil) != nil {
		t.Fatal("no test-level answer leaves onlyTests nil, so the package-level path runs")
	}
}
