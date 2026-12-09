package impact

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPickSkipsAnUnmappedFunctionOwnedByAnotherPackage(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestHit(t *testing.T) {}\nfunc TestMiss(t *testing.T) {}\n")
	write("z/z_test.go", "package z\n\nimport \"testing\"\n\nfunc TestZ(t *testing.T) {}\n")
	m := Map{ok: true, pkgs: map[string]*pkgState{
		"example.com/im/a": {dir: "a", tests: []string{"TestHit", "TestMiss"}, funcs: map[string]funcState{
			"a/a.go#Hit":  {tests: []int{0}},
			"z/z.go#Lone": {unmapped: true},
		}},
		"example.com/im/z": {dir: "z", tests: []string{"TestZ"}, funcs: map[string]funcState{
			"z/z.go#Lone": {},
			"a/a.go#Hit":  {unmapped: true},
		}},
	}}
	changes := []fileChange{{funcs: []string{"a/a.go#Hit", "z/z.go#Lone"}}}
	gotA := m.pick(root, "example.com/im/a", changes)
	if gotA.All || !slices.Equal(gotA.Tests, []string{"TestHit"}) {
		t.Fatalf("package a: %+v, want TestHit", gotA)
	}
	gotZ := m.pick(root, "example.com/im/z", changes)
	if !gotZ.All {
		t.Fatalf("package z: %+v, want every test, since no learned test covers its changed function", gotZ)
	}
}
