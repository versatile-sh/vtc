package jsgraph

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Inputs returns, sorted and root-relative, every file whose change Affected maps to file: its imports and the shared
// run-all inputs; complete is false when file is outside the graph or reaches anything Affected cannot follow.
func (g *Graph) Inputs(file string) (files []string, complete bool) {
	if g.s.broken != "" {
		return nil, false
	}
	rel := g.rel(file)
	id, ok := g.index[rel]
	if !ok || !g.scanned[id] {
		return nil, false
	}
	complete = g.whole && g.taint[id] == ""
	set := map[string]bool{}
	for _, f := range g.shared {
		set[f] = true
	}
	for n, in := range g.closure([]int{id}, g.deps) {
		if !in || n == id {
			continue
		}
		if g.taint[n] != "" {
			complete = false
		}
		f := g.files[n]
		if strings.HasPrefix(f, "../") {
			complete = false
			continue
		}
		if !slices.Contains(strings.Split(f, "/"), "node_modules") {
			set[f] = true
		}
	}
	dir, name := path.Split(rel)
	if snap := path.Join(dir, "__snapshots__", name+".snap"); fileExists(filepath.Join(g.root, filepath.FromSlash(snap))) {
		set[snap] = true
	}
	delete(set, rel)
	for f := range set {
		files = append(files, f)
	}
	slices.Sort(files)
	return files, complete
}

// ImportedBy returns every module that imports file, directly or not, root-relative and sorted; known is false when the graph cannot vouch for it:
// file outside it, a broken graph, or a computed import in a runtime module.
func (g *Graph) ImportedBy(file string, runtime []string) (importers []string, known bool) {
	if g.s.broken != "" {
		return nil, false
	}
	id, ok := g.index[g.rel(file)]
	if !ok || !g.scanned[id] {
		return nil, false
	}
	for _, r := range runtime {
		if rid, ok := g.index[g.rel(r)]; ok && g.taint[rid] != "" && !strings.HasPrefix(g.taint[rid], "unresolved import") {
			return nil, false
		}
	}
	for n, in := range g.closure([]int{id}, g.rdeps) {
		if in && n != id {
			importers = append(importers, g.files[n])
		}
	}
	slices.Sort(importers)
	return importers, true
}
