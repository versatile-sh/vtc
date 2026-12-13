package golist_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/golist"
)

type goRunner struct{}

func (goRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	return cmd.Output()
}

func TestImportsKeepsLocalPackagesAndTheirEdges(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.24\n",
		"a/a.go": "package a\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/m/b\"\n)\n\n// A prints.\nfunc A() { fmt.Println(b.B) }\n",
		"b/b.go": "package b\n\n// B is a value.\nconst B = 1\n",
		"c/c.go": "package c\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roots, edges, err := golist.Imports(t.Context(), goRunner{}, root, []string{"./a"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.com/m/a"}; !slices.Equal(roots, want) {
		t.Fatalf("roots %v, want %v", roots, want)
	}
	if want := map[string][]string{"example.com/m/a": {"example.com/m/b"}, "example.com/m/b": nil}; !reflect.DeepEqual(edges, want) {
		t.Fatalf("edges %v, want %v", edges, want)
	}
}

func TestBareAndLocal(t *testing.T) {
	for in, want := range map[string]string{"p": "p", "p [p.test]": "p", "p_test [p.test]": "p_test"} {
		if got := golist.Bare(in); got != want {
			t.Errorf("Bare(%q) = %q, want %q", in, got, want)
		}
	}
	var none *golist.Module
	cases := []struct {
		m    *golist.Module
		want bool
	}{
		{none, false},
		{&golist.Module{Main: true}, true},
		{&golist.Module{Replace: &golist.Module{Path: "../lib"}}, true},
		{&golist.Module{Replace: &golist.Module{Path: "example.com/fork", Version: "v1.0.0"}}, false},
		{&golist.Module{Path: "example.com/dep", Version: "v1.2.3"}, false},
	}
	for _, c := range cases {
		if got := c.m.Local(); got != c.want {
			t.Errorf("Local(%+v) = %v, want %v", c.m, got, c.want)
		}
	}
}
