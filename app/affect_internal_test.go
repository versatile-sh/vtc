package app

import (
	"maps"
	"slices"
	"testing"

	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	vxcselect "github.com/versatile-sh/vtc/internal/selector/vxc"
)

func TestOnlyTheProcessRegistryNarrowsToTestLevelAndOnlyWhenAskedFor(t *testing.T) {
	environ := []string{"PATH=/bin", vxcselect.EnableVar + "=vxc"}
	base := DefaultRegistry(environ)
	if sel := base.Selectors[gotestselect.Name].(gotestselect.Selector); sel.Narrower != nil {
		t.Fatalf("a registry built for any environment runs no in-process vxc: %+v", sel.Narrower)
	}
	if off := base.WithTestLevel([]string{"PATH=/bin"}); off.Selectors[gotestselect.Name].(gotestselect.Selector).Narrower != nil {
		t.Fatal("WithTestLevel narrows without SHINSOKU_SELECT_TESTS=vxc")
	}
	if off := base.WithTestLevel([]string{vxcselect.EnableVar + "=off"}); off.Selectors[gotestselect.Name].(gotestselect.Selector).Narrower != nil {
		t.Fatal("WithTestLevel narrows with SHINSOKU_SELECT_TESTS=off")
	}
	full := base.WithTestLevel(environ)
	n, ok := full.Selectors[gotestselect.Name].(gotestselect.Selector).Narrower.(vxcselect.Narrower)
	if !ok || !slices.Equal(n.Environ, environ) {
		t.Fatalf("WithTestLevel wires the vxc narrower with the environment: %+v", full.Selectors[gotestselect.Name])
	}
	if base.Selectors[gotestselect.Name].(gotestselect.Selector).Narrower != nil {
		t.Fatal("WithTestLevel leaves the registry it came from unchanged")
	}
}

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
