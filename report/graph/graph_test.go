package graph_test

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	coregraph "github.com/versatile-sh/shinsoku/core/graph"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/graph"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func fixture(t *testing.T, packages bool) coregraph.Graph {
	t.Helper()
	g := port.Gate{Name: "check", Steps: []port.Step{
		{ID: "build", Run: []string{"go build ./..."}},
		{ID: "lint", Run: []string{"golangci-lint run"}, Needs: []string{"build"}, Locks: []string{"gocache"}},
		{ID: "test", Run: []string{"go test ./..."}, Needs: []string{"build"}, Locks: []string{"gocache"},
			Split: &port.Split{By: "gotest", Target: 2 * time.Minute}},
		{ID: "e2e:ui.v2", Run: []string{`sh -c "echo \"hi\""`}, Dir: "web", Needs: []string{"test"},
			Split: &port.Split{By: "gotest", Shards: 4}},
	}}
	var level *coregraph.GoLevel
	if packages {
		level = &coregraph.GoLevel{
			Covers:  map[string][]string{"test": {"example.com/m/a", "example.com/m/b"}, "build": {"example.com/m/cmd/app"}},
			Imports: map[string][]string{"example.com/m/cmd/app": {"example.com/m/a"}, "example.com/m/a": {"example.com/m/b"}, "example.com/m/b": nil},
		}
	}
	out, err := coregraph.Build(g, level)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestGolden(t *testing.T) {
	for _, tc := range []struct {
		file     string
		packages bool
	}{
		{"tasks.dot", false}, {"tasks.mmd", false}, {"tasks.json", false},
		{"packages.dot", true}, {"packages.mmd", true}, {"packages.json", true},
	} {
		t.Run(tc.file, func(t *testing.T) {
			format, err := graph.FormatOf(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if err := graph.Write(&got, fixture(t, tc.packages), format); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join("testdata", tc.file+".golden")
			if *update {
				if err := os.WriteFile(path, got.Bytes(), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Fatalf("%s differs from its golden file; run go test -update and review the diff\ngot:\n%s", tc.file, got.String())
			}
			var again bytes.Buffer
			if err := graph.Write(&again, fixture(t, tc.packages), format); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), again.Bytes()) {
				t.Fatal("two renders of the same graph differ")
			}
		})
	}
}

func TestFormatOf(t *testing.T) {
	for name, want := range map[string]string{"": "dot", "g.dot": "dot", "g.gv": "dot", "g.MMD": "mermaid", "g.mermaid": "mermaid", "x/g.json": "json"} {
		if got, err := graph.FormatOf(name); err != nil || got != want {
			t.Errorf("FormatOf(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"g.png", "graph"} {
		if _, err := graph.FormatOf(name); !errors.Is(err, port.ErrInvalid) {
			t.Errorf("FormatOf(%q) err %v, want ErrInvalid", name, err)
		}
	}
}
