package gotest_test

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/selector/gotest"
)

func packageLevel() port.Selection {
	return port.Selection{Units: []string{"m/a", "m/b", "m/c"}, Others: []string{"m/z"}, Reason: "m/a changed"}
}

func TestNarrowKeepsThePackageSelectionWhenTheNarrowerFails(t *testing.T) {
	sel := packageLevel()
	got := gotest.Narrow(sel, gotest.Narrowing{Tests: map[string][]string{"m/a": {"TestA"}}}, errors.New("vxc: exit 2"))
	if got.All || got.Tests != nil || !slices.Equal(got.Units, sel.Units) || !strings.Contains(got.Reason, "test level skipped: vxc: exit 2") {
		t.Fatalf("a failed narrowing keeps every test of the selected packages: %+v", got)
	}
}

func TestNarrowWidensToEveryPackageWhenTheChangeReachesAll(t *testing.T) {
	got := gotest.Narrow(packageLevel(), gotest.Narrowing{All: true, Engine: "vxc/test v0.1.0", Reason: "module file go.mod selects every package"}, nil)
	if !got.All || got.Units != nil || got.Tests != nil || got.Reason != "vxc/test v0.1.0: module file go.mod selects every package" {
		t.Fatalf("All from the narrower runs every package: %+v", got)
	}
}

func TestNarrowCutsEachSelectedPackageToItsTests(t *testing.T) {
	n := gotest.Narrowing{
		Whole:  []string{"m/b"},
		Tests:  map[string][]string{"m/a": {"TestHit", "TestAlso"}, "m/z": {"TestOutside"}},
		Engine: "vxc/test v0.1.0",
	}
	got := gotest.Narrow(packageLevel(), n, nil)
	want := map[string][]string{"m/a": {"TestHit", "TestAlso"}, "m/c": {}}
	if got.All || !slices.Equal(got.Units, packageLevel().Units) || !maps.EqualFunc(got.Tests, want, slices.Equal[[]string]) {
		t.Fatalf("listed tests run, a whole package is left out of Tests, the rest compiles only: %+v", got.Tests)
	}
	if !strings.Contains(got.Reason, "2 tests in 1 packages, 1 whole, 1 compiled only") {
		t.Fatalf("the reason counts the cut: %q", got.Reason)
	}
}

func TestNarrowLeavesTestsUnsetWhenEveryPackageRunsWhole(t *testing.T) {
	got := gotest.Narrow(packageLevel(), gotest.Narrowing{Whole: []string{"m/a", "m/b", "m/c"}, Engine: "vxc/test"}, nil)
	if got.Tests != nil || got.All {
		t.Fatalf("no cut when every package runs whole: %+v", got)
	}
}
