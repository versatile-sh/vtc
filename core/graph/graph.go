// Package graph builds the task graph of a gate: steps, needs, locks, splits and, when asked, the Go packages each step
// covers with the imports between them. Pure and deterministic: every list is sorted.
package graph

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/port"
)

// Schema is the version of the JSON form of a Graph; it changes only when a field changes meaning or disappears.
const Schema = 1

// Graph is the task graph of one gate.
type Graph struct {
	Schema   int       `json:"schema"`
	Gate     string    `json:"gate"`
	Tasks    []Task    `json:"tasks"`
	Locks    []Lock    `json:"locks,omitempty"`
	Packages []Package `json:"packages,omitempty"`
}

// Task is one step: what it runs, what it needs, the locks it holds, its split and the Go packages it covers.
type Task struct {
	ID       string   `json:"id"`
	Run      []string `json:"run"`
	Dir      string   `json:"dir,omitempty"`
	Needs    []string `json:"needs,omitempty"`
	Locks    []string `json:"locks,omitempty"`
	Isolate  string   `json:"isolate,omitempty"`
	Split    *Split   `json:"split,omitempty"`
	Packages []string `json:"packages,omitempty"`
}

// Split is how a task is sharded: the splitter and one of Target or Shards.
type Split struct {
	By     string `json:"by"`
	Target string `json:"target,omitempty"`
	Shards int    `json:"shards,omitempty"`
}

// Lock is a named exclusive resource and the tasks that hold it.
type Lock struct {
	Name  string   `json:"name"`
	Tasks []string `json:"tasks"`
}

// Package is one Go package of the main or a workspace module and the packages of the graph it imports.
type Package struct {
	ImportPath string   `json:"import_path"`
	Imports    []string `json:"imports,omitempty"`
}

// GoLevel is the package level: the packages each step id covers and the import edges between packages.
type GoLevel struct {
	Covers  map[string][]string
	Imports map[string][]string
}

// Build returns the graph of g, with the package level when level is not nil; a needs cycle, an unknown need or a
// covered step that is not in g is an error that wraps port.ErrInvalid and names the cycle or the step.
func Build(g port.Gate, level *GoLevel) (Graph, error) {
	if err := plan.Validate(g); err != nil {
		return Graph{}, err
	}
	out := Graph{Schema: Schema, Gate: g.Name}
	holders := map[string][]string{}
	known := map[string]bool{}
	for _, s := range g.Steps {
		known[s.ID] = true
		t := Task{ID: s.ID, Run: slices.Clone(s.Run), Dir: s.Dir, Isolate: s.Isolate, Needs: sorted(s.Needs), Locks: sorted(s.Locks)}
		if s.Split != nil {
			t.Split = &Split{By: s.Split.By, Shards: s.Split.Shards}
			if s.Split.Target > 0 {
				t.Split.Target = s.Split.Target.String()
			}
		}
		for _, l := range t.Locks {
			holders[l] = append(holders[l], s.ID)
		}
		out.Tasks = append(out.Tasks, t)
	}
	slices.SortFunc(out.Tasks, func(a, b Task) int { return strings.Compare(a.ID, b.ID) })
	for _, name := range slices.Sorted(maps.Keys(holders)) {
		out.Locks = append(out.Locks, Lock{Name: name, Tasks: sorted(holders[name])})
	}
	if level == nil {
		return out, nil
	}
	pkgs := map[string]bool{}
	for _, id := range slices.Sorted(maps.Keys(level.Covers)) {
		if !known[id] {
			return Graph{}, plan.Error(fmt.Sprintf("gate %q has no step %q, yet the package level says it covers packages (fix: cover only steps of the gate)", g.Name, id))
		}
		for _, p := range level.Covers[id] {
			pkgs[p] = true
		}
	}
	for p := range level.Imports {
		pkgs[p] = true
	}
	for i := range out.Tasks {
		out.Tasks[i].Packages = sorted(level.Covers[out.Tasks[i].ID])
	}
	for _, p := range slices.Sorted(maps.Keys(pkgs)) {
		var imports []string
		for _, q := range level.Imports[p] {
			if pkgs[q] && q != p {
				imports = append(imports, q)
			}
		}
		out.Packages = append(out.Packages, Package{ImportPath: p, Imports: sorted(imports)})
	}
	if cycle := importCycle(out.Packages); cycle != nil {
		return Graph{}, plan.Error(fmt.Sprintf("gate %q: the packages import each other in a cycle: %s (fix: break the import cycle)", g.Name, strings.Join(cycle, " -> ")))
	}
	return out, nil
}

func importCycle(pkgs []Package) []string {
	edges := make(map[string][]string, len(pkgs))
	for _, p := range pkgs {
		edges[p.ImportPath] = p.Imports
	}
	state := map[string]int{}
	var stack []string
	var visit func(p string) []string
	visit = func(p string) []string {
		state[p] = 1
		stack = append(stack, p)
		for _, q := range edges[p] {
			switch state[q] {
			case 1:
				return append(slices.Clone(stack[slices.Index(stack, q):]), q)
			case 0:
				if c := visit(q); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[p] = 2
		return nil
	}
	for _, p := range pkgs {
		if state[p.ImportPath] == 0 {
			if c := visit(p.ImportPath); c != nil {
				return c
			}
		}
	}
	return nil
}

func sorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
