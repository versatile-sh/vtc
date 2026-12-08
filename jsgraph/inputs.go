package jsgraph

import (
	"slices"
	"strings"
)

// Inputs returns, sorted and root-relative, the files file reaches through its imports, without itself or node_modules;
// complete is false when file is outside the graph or reaches an opaque, unresolved or outside-the-root module.
func (g *Graph) Inputs(file string) (files []string, complete bool) {
	if g.s.broken != "" {
		return nil, false
	}
	id, ok := g.index[g.rel(file)]
	if !ok || !g.scanned[id] {
		return nil, false
	}
	complete = g.taint[id] == ""
	for n, in := range g.closure([]int{id}, g.deps) {
		if !in || n == id {
			continue
		}
		if g.taint[n] != "" {
			complete = false
		}
		rel := g.files[n]
		if strings.HasPrefix(rel, "../") {
			complete = false
			continue
		}
		if slices.Contains(strings.Split(rel, "/"), "node_modules") {
			continue
		}
		files = append(files, rel)
	}
	slices.Sort(files)
	return files, complete
}
