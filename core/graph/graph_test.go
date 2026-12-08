package graph_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/core/graph"
	"github.com/versatile-sh/shinsoku/port"
)

func gate() port.Gate {
	return port.Gate{Name: "check", Steps: []port.Step{
		{ID: "test", Run: []string{"go test ./..."}, Needs: []string{"build"}, Locks: []string{"gocache"},
			Split: &port.Split{By: "gotest", Target: 2 * time.Minute}},
		{ID: "build", Run: []string{"go build ./..."}},
		{ID: "lint", Run: []string{"golangci-lint run"}, Needs: []string{"build"}, Locks: []string{"gocache"}},
	}}
}

func TestBuildSortsTasksAndGroupsLocks(t *testing.T) {
	g, err := graph.Build(gate(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, task := range g.Tasks {
		ids = append(ids, task.ID)
	}
	if want := []string{"build", "lint", "test"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("tasks %v, want %v", ids, want)
	}
	if want := []graph.Lock{{Name: "gocache", Tasks: []string{"lint", "test"}}}; !reflect.DeepEqual(g.Locks, want) {
		t.Fatalf("locks %+v, want %+v", g.Locks, want)
	}
	if s := g.Tasks[2].Split; s == nil || s.By != "gotest" || s.Target != "2m0s" {
		t.Fatalf("split %+v", s)
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	a := gate()
	b := gate()
	b.Steps[0], b.Steps[2] = b.Steps[2], b.Steps[0]
	level := func(imports []string) *graph.GoLevel {
		return &graph.GoLevel{Covers: map[string][]string{"test": {"m/b", "m/a"}}, Imports: map[string][]string{"m/a": imports, "m/b": nil}}
	}
	ga, err := graph.Build(a, level([]string{"m/b", "fmt"}))
	if err != nil {
		t.Fatal(err)
	}
	gb, err := graph.Build(b, level([]string{"fmt", "m/b", "m/b"}))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ga, gb) {
		t.Fatalf("same gate in another order gave another graph:\n%+v\n%+v", ga, gb)
	}
	if want := []graph.Package{{ImportPath: "m/a", Imports: []string{"m/b"}}, {ImportPath: "m/b"}}; !reflect.DeepEqual(ga.Packages, want) {
		t.Fatalf("packages %+v, want %+v", ga.Packages, want)
	}
}

func TestBuildNamesANeedsCycle(t *testing.T) {
	g := port.Gate{Name: "check", Steps: []port.Step{
		{ID: "a", Run: []string{"true"}, Needs: []string{"c"}},
		{ID: "b", Run: []string{"true"}, Needs: []string{"a"}},
		{ID: "c", Run: []string{"true"}, Needs: []string{"b"}},
	}}
	_, err := graph.Build(g, nil)
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "a -> c -> b -> a") {
		t.Fatalf("err %v, want the cycle a -> c -> b -> a named", err)
	}
}

func TestBuildNamesAnImportCycle(t *testing.T) {
	level := &graph.GoLevel{Imports: map[string][]string{"m/a": {"m/b"}, "m/b": {"m/a"}}}
	_, err := graph.Build(gate(), level)
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "m/a -> m/b -> m/a") {
		t.Fatalf("err %v, want the import cycle named", err)
	}
}

func TestBuildRefusesCoversOfAnUnknownStep(t *testing.T) {
	_, err := graph.Build(gate(), &graph.GoLevel{Covers: map[string][]string{"nope": {"m/a"}}})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("err %v, want the unknown step named", err)
	}
}
