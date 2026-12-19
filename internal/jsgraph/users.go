package jsgraph

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// OtherUser returns a module that uses one of the changed files, directly or through other modules, and that no test imports, such as a server
// script, or "" when the tests are the only users the graph holds.
func (g *Graph) OtherUser(changed, tests []string) string {
	used := g.closure(g.ids(tests), g.deps)
	for id, uses := range g.closure(g.ids(changed), g.rdeps) {
		if uses && !used[id] {
			return g.files[id]
		}
	}
	return ""
}

// Reached returns every file test imports, directly or through other modules, relative to the root, with ../ for one outside it; what
// lies in a node_modules folder is left out.
func (g *Graph) Reached(test string) []string {
	var out []string
	for id, in := range g.closure(g.ids([]string{test}), g.deps) {
		if in && !g.behind[id] && !slices.Contains(strings.Split(g.files[id], "/"), "node_modules") {
			out = append(out, g.files[id])
		}
	}
	slices.Sort(out)
	return out
}

// Shared returns the files every test depends on: manifests and tool configs, mocks, and the global inputs with what they import.
func (g *Graph) Shared() []string { return slices.Clone(g.shared) }

// Beyond returns what the modules a test imports take from outside the project, as node:<module>, pkg:<package> or file:<path>, and reports
// whether match holds for the text of one of those modules; a module that cannot be read matches.
func (g *Graph) Beyond(test string, match func(text string) bool) (outside []string, matched bool) {
	for id, in := range g.closure(g.ids([]string{test}), g.deps) {
		if !in || slices.Contains(strings.Split(g.files[id], "/"), "node_modules") {
			continue
		}
		outside = append(outside, g.outside[id]...)
		if !matched && g.scanned[id] {
			text, err := os.ReadFile(filepath.Clean(g.abs(id)))
			matched = err != nil || match(string(text))
		}
	}
	slices.Sort(outside)
	return slices.Compact(outside), matched
}

// GlobalText returns the text of the global files and of every module they import; ok is false when one cannot be read.
func (g *Graph) GlobalText() (text string, ok bool) {
	var b strings.Builder
	for id, in := range g.closure(g.ids(g.s.global), g.deps) {
		if !in || !g.scanned[id] {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(g.abs(id)))
		if err != nil {
			return "", false
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String(), true
}

func (g *Graph) ids(files []string) []int {
	var out []int
	for _, f := range files {
		if id, ok := g.index[g.rel(f)]; ok {
			out = append(out, id)
		}
	}
	return out
}
