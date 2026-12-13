package depwarm_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/depwarm"
	"github.com/versatile-sh/vtc/internal/golist"
)

func TestBuildFlagsKeepOnlyWhatChangesTheBuild(t *testing.T) {
	got := depwarm.BuildFlags([]string{"-race", "-count=1", "-timeout", "0", "--tags", "a,b", "-v", "-covermode=atomic", "-run", "TestX", "-gcflags=-N"})
	want := []string{"-race", "-tags=a,b", "-covermode=atomic", "-gcflags=-N"}
	if !slices.Equal(got, want) {
		t.Fatalf("BuildFlags = %q, want %q", got, want)
	}
	if got := depwarm.ListFlags([]string{"-race", "-vet=off"}); !slices.Equal(got, []string{"-race"}) {
		t.Fatalf("ListFlags = %q: go list takes no -vet", got)
	}
}

func TestImportsAreTheNonLocalImportsOfLocalPackagesAndTheirTests(t *testing.T) {
	main := &golist.Module{Path: "example.com/m", Main: true}
	replaced := &golist.Module{Path: "example.com/r", Replace: &golist.Module{Path: "../r"}}
	lib := &golist.Module{Path: "example.com/lib", Version: "v1.0.0"}
	pkgs := []golist.Package{
		{ImportPath: "example.com/m/a", Module: main, Imports: []string{"fmt", "example.com/lib", "example.com/m/b", "example.com/r"}},
		{ImportPath: "example.com/m/a [example.com/m/a.test]", Module: main, Imports: []string{"testing", "example.com/lib/x"}},
		{ImportPath: "example.com/m/a.test", Module: main, Imports: []string{"testing/internal/testdeps", "os"}},
		{ImportPath: "example.com/m/b", Module: main, Imports: []string{"C", "unsafe"}},
		{ImportPath: "example.com/r", Module: replaced, Imports: []string{"example.com/lib/y"}},
		{ImportPath: "example.com/lib", Module: lib, Imports: []string{"example.com/lib/internal/z"}},
		{ImportPath: "fmt", Standard: true, Imports: []string{"internal/fmtsort"}},
	}
	want := []string{"example.com/lib", "example.com/lib/x", "example.com/lib/y", "fmt", "testing"}
	if got := depwarm.Imports(pkgs); !slices.Equal(got, want) {
		t.Fatalf("Imports = %q, want %q", got, want)
	}
}

func TestCountSeparatesCompiledFromCachedDependencies(t *testing.T) {
	graph := []byte(`[
		{"ID":0,"Mode":"build","Package":"fmt"},
		{"ID":1,"Mode":"build","Package":"example.com/lib","Cmd":["compile"]},
		{"ID":2,"Mode":"vet","Package":"example.com/lib","Cmd":["vet"]},
		{"ID":3,"Mode":"build","Package":"example.com/m/a","Cmd":["compile"]},
		{"ID":4,"Mode":"build","Package":"example.com/m/a [example.com/m/a.test]","Cmd":["compile"]},
		{"ID":5,"Mode":"link","Package":"example.com/m/a.test","Cmd":["link"]}
	]`)
	local := func(p string) bool { return p == "example.com/m/a" }
	c, err := depwarm.Count(graph, func(p string) bool { return depwarm.Dependency(p, local) })
	if err != nil {
		t.Fatal(err)
	}
	if c.Built != 2 || !slices.Equal(c.Compiled, []string{"example.com/lib"}) || !slices.Equal(c.Vetted, []string{"example.com/lib"}) {
		t.Fatalf("Count = %+v", c)
	}
}
