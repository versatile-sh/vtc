package gotest_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func TestClosureForUnitsHoldsTheirTestVariantsAndDependencies(t *testing.T) {
	r := &depsRunner{out: strings.ReplaceAll(fixture(t, "deps.json"), "ROOT", "/r")}
	g, err := gotest.New(r)
	if err != nil {
		t.Fatal(err)
	}
	c, err := g.Closure(t.Context(), "/r", nil)
	if err != nil || !slices.Equal(r.args, []string{"go", "list", "-deps", "-test", gotest.ClosureJSON, "./..."}) {
		t.Fatalf("%v %v", r.args, err)
	}
	var got []string
	for _, p := range c.For([]string{"example.com/m/b"}) {
		got = append(got, p.ImportPath)
		if p.ImportPath == "example.com/m/b" && !slices.Contains(p.Files, "data.txt") {
			t.Errorf("embedded files are missing: %v", p.Files)
		}
	}
	want := []string{"example.com/m/a", "example.com/m/b", "example.com/m/b.test", "example.com/m/b_test [example.com/m/b.test]", "example.com/m/c"}
	if !slices.Equal(got, want) {
		t.Fatalf("closure of b: %v", got)
	}
	if all := c.For(nil); len(all) != 11 {
		t.Fatalf("the whole closure has %d packages", len(all))
	}
}

func TestClosureFailsOnAnyListingError(t *testing.T) {
	g, err := gotest.New(&depsRunner{err: errors.New("exit status 1")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Closure(t.Context(), "/r", []string{"./..."}); err == nil {
		t.Fatal("a failed listing gave a closure")
	}
	g, _ = gotest.New(&depsRunner{out: "{not json"})
	if _, err := g.Closure(t.Context(), "/r", nil); err == nil {
		t.Fatal("unreadable output gave a closure")
	}
}
