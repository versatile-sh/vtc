package impact

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Select returns, for each affected package, the tests a change can reach.
// Narrowing is kept only when every changed path is a body-only Go change the map can prove; any doubt selects every test of every affected package.
func (m Map) Select(root string, changed, affected []string) map[string]Pick {
	out := make(map[string]Pick, len(affected))
	if !m.ok {
		for _, pkg := range affected {
			out[pkg] = Pick{All: true, Reason: "impact map is empty"}
		}
		return out
	}
	paths := append([]string(nil), changed...)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	kind, reason := m.classify(root, paths)
	if reason != "" {
		for _, pkg := range affected {
			out[pkg] = Pick{All: true, Reason: reason}
		}
		return out
	}
	for _, pkg := range affected {
		out[pkg] = m.pick(root, pkg, kind)
	}
	return out
}

type fileChange struct {
	funcs   []string
	testPkg string
	tests   []string
	testAll bool
	testWhy string
}

func (m Map) classify(root string, paths []string) ([]fileChange, string) {
	var changes []fileChange
	for _, raw := range paths {
		rel, ok := cleanRel(raw)
		if !ok {
			return nil, raw + " is not a project path"
		}
		base := path.Base(rel)
		switch base {
		case "go.mod", "go.sum", "go.work", "go.work.sum":
			return nil, base + " changed, which can change every package"
		}
		if path.Ext(rel) != ".go" {
			return nil, rel + " is not a Go file, so a test of any package may read it"
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Lstat(abs); err != nil {
			if os.IsNotExist(err) {
				return nil, rel + " was deleted"
			}
			return nil, "cannot read " + rel
		}
		src, err := os.ReadFile(filepath.Clean(abs))
		if err != nil {
			return nil, "cannot read " + rel
		}
		_, inSnap := m.Files[rel]
		if !inSnap {
			ch, reason := m.newTestFile(rel, src)
			if reason != "" {
				return nil, reason
			}
			if ch != nil {
				changes = append(changes, *ch)
			}
			continue
		}
		info, err := analyze(abs, rel, rel, src)
		if err != nil {
			return nil, "cannot parse " + rel
		}
		have, ok := m.skel[rel]
		if !ok {
			return nil, "no skeleton for " + rel
		}
		if have != info.skel {
			return nil, "skeleton changed: " + rel
		}
		ch, reason := m.diffBodies(rel, info)
		if reason != "" {
			return nil, reason
		}
		if ch != nil {
			changes = append(changes, *ch)
		}
	}
	return changes, ""
}

func (m Map) newTestFile(rel string, src []byte) (*fileChange, string) {
	if !strings.HasSuffix(rel, "_test.go") {
		return nil, rel + " is outside the learned snapshot"
	}
	tests, ok, err := testsOnly(src)
	if err != nil {
		return nil, "cannot parse " + rel
	}
	owner, found := m.owner(rel)
	if !found {
		return nil, rel + " is outside a learned package"
	}
	if !ok {
		return &fileChange{testPkg: owner, testAll: true, testWhy: rel + " is a new test file that is not only tests"}, ""
	}
	return &fileChange{testPkg: owner, tests: tests}, ""
}

func (m Map) diffBodies(rel string, info fileInfo) (*fileChange, string) {
	owner, found := m.owner(rel)
	if !found {
		return nil, rel + " is outside a learned package"
	}
	var changed []fnMeta
	for _, fn := range deduped(info.funcs) {
		have, ok := m.lookupHash(fn.id)
		if !ok || have != fn.hash {
			changed = append(changed, fn)
		}
	}
	if len(changed) == 0 {
		return nil, ""
	}
	if info.test {
		var tests []string
		for _, fn := range changed {
			if fn.recv || !fn.test {
				return &fileChange{testPkg: owner, testAll: true, testWhy: rel + " changed a helper, TestMain or init"}, ""
			}
			tests = append(tests, fn.name)
		}
		return &fileChange{testPkg: owner, tests: tests}, ""
	}
	var ids []string
	for _, fn := range changed {
		if isInitID(fn.id) {
			return nil, "init body changed: " + fn.id
		}
		if fn.empty || !m.mapped(fn.id) {
			return nil, "unmapped function changed: " + fn.id
		}
		ids = append(ids, fn.id)
	}
	return &fileChange{funcs: ids}, ""
}

func (m Map) pick(root, importPath string, changes []fileChange) Pick {
	pkg, ok := m.pkgs[importPath]
	if !ok {
		return Pick{All: true, Reason: importPath + " was not learned"}
	}
	if pkg.opaque {
		if pkg.why != "" {
			return Pick{All: true, Reason: pkg.why}
		}
		return Pick{All: true, Reason: importPath + " is opaque"}
	}
	for _, ch := range changes {
		if ch.testAll && ch.testPkg == importPath {
			return Pick{All: true, Reason: ch.testWhy}
		}
	}
	names := map[string]bool{}
	for _, n := range pkg.always {
		if n >= 0 && n < len(pkg.tests) {
			names[pkg.tests[n]] = true
		}
	}
	fresh, err := currentTests(root, pkg)
	if err != nil {
		return Pick{All: true, Reason: "cannot read the tests of " + importPath}
	}
	have := map[string]bool{}
	for _, n := range pkg.tests {
		have[n] = true
	}
	for _, n := range fresh {
		if !have[n] {
			names[n] = true
		}
	}
	for _, ch := range changes {
		if ch.testPkg == importPath {
			for _, n := range ch.tests {
				names[n] = true
			}
		}
		for _, id := range ch.funcs {
			fn, ok := pkg.funcs[id]
			file, _, _ := strings.Cut(id, "#")
			if !ok || fn.unmapped {
				if path.Dir(file) == pkg.dir {
					return Pick{All: true, Reason: "unmapped function changed: " + id}
				}
				continue
			}
			if !slices.ContainsFunc(fn.tests, func(n int) bool { return n >= 0 && n < len(pkg.tests) }) {
				return Pick{All: true, Reason: "no learned test of " + importPath + " covers " + id + ", so every test runs"}
			}
			for _, n := range fn.tests {
				if n >= 0 && n < len(pkg.tests) {
					names[pkg.tests[n]] = true
				}
			}
		}
	}
	tests := make([]string, 0, len(names))
	for n := range names {
		tests = append(tests, n)
	}
	slices.Sort(tests)
	reason := "no changed code is linked into its tests"
	if len(tests) > 0 {
		reason = "learned tests that can reach the change"
	}
	return Pick{Tests: tests, Reason: reason}
}

func (m Map) owner(rel string) (string, bool) {
	dir := path.Dir(rel)
	var found string
	n := 0
	for pkg, st := range m.pkgs {
		if st.dir == dir {
			found = pkg
			n++
		}
	}
	if n != 1 {
		return "", false
	}
	return found, true
}

func (m Map) lookupHash(id string) (string, bool) {
	for _, st := range m.pkgs {
		if fn, ok := st.funcs[id]; ok && fn.hash != "" {
			return fn.hash, true
		}
	}
	return "", false
}

func (m Map) mapped(id string) bool {
	for _, st := range m.pkgs {
		if st.opaque {
			continue
		}
		fn, ok := st.funcs[id]
		if ok && !fn.unmapped && !fn.empty {
			return true
		}
	}
	return false
}

func currentTests(root string, pkg *pkgState) ([]string, error) {
	dir := pkg.dir
	if dir == "." {
		dir = ""
	}
	abs := filepath.Join(root, filepath.FromSlash(dir))
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	var names []string
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Clean(filepath.Join(abs, e.Name())))
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), src, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s", e.Name())
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if ok && isListedTest(fn) && !seen[fn.Name.Name] {
				seen[fn.Name.Name] = true
				names = append(names, fn.Name.Name)
			}
		}
	}
	return names, nil
}

func deduped(funcs []fnMeta) []fnMeta {
	seen := map[string]int{}
	var out []fnMeta
	for _, fn := range funcs {
		if i, ok := seen[fn.id]; ok {
			prev := out[i]
			if len(fn.hash) >= len(prev.hash) {
				prev.hash = fn.hash
			}
			prev.empty = prev.empty && fn.empty
			out[i] = prev
			continue
		}
		seen[fn.id] = len(out)
		out = append(out, fn)
	}
	return out
}

func cleanRel(p string) (string, bool) {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return "", false
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", false
	}
	return c, true
}
