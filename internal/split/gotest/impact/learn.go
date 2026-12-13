package impact

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

// LearnOptions configures Learn.
type LearnOptions struct {
	// Root is the project root.
	Root string
	// Dir is the module directory the commands run in.
	Dir string
	// Packages are the import paths to learn.
	Packages []string
	// Flags are the go build flags of the step, placed on go test -c.
	Flags []string
	// TestFlags are the step's test binary flags (-test.short…), placed on every single-test run.
	TestFlags []string
	// Env holds extra KEY=VAL pairs for the commands.
	Env []string
	// Parallel is how many single-test runs happen at once. Zero means 4.
	Parallel int
	// Key is the caller key, stored verbatim.
	Key string
	// Files is the digest snapshot of the tree being learned, stored verbatim.
	Files map[string]string
	// Twice learns two times. A test whose covered functions differ is Always.
	Twice bool
}

type withEnv interface {
	WithEnv(map[string]string) gotest.Runner
}

// Learn builds a Map by compiling each package with coverage and running its top-level tests one at a time.
// A package whose tests cannot be proved is stored opaque, so Select answers every test of it.
func Learn(ctx context.Context, r gotest.Runner, o LearnOptions) (Map, error) {
	if r == nil {
		return Map{}, fmt.Errorf("learn impact: nil runner")
	}
	if o.Dir == "" {
		return Map{}, fmt.Errorf("learn impact: empty module directory")
	}
	root := o.Root
	if root == "" {
		root = o.Dir
	}
	r = runnerWithEnv(r, o.Env)
	version, err := goVersion(ctx, r, o.Dir)
	if err != nil {
		return Map{}, err
	}
	testFlags, err := goflagsTestFlags(ctx, r, o.Dir)
	if err != nil {
		return Map{}, err
	}
	testFlags = append(testFlags, o.TestFlags...)
	listed, closure, deps, err := listModule(ctx, r, o.Dir, o.Flags)
	if err != nil {
		return Map{}, err
	}
	files, byImport, err := readTree(root, o.Dir, listed)
	if err != nil {
		return Map{}, err
	}
	spawning := spawningPackages(listed, files)
	for _, d := range deps {
		if dependencySpawns(d) {
			spawning[d.ImportPath] = true
		}
	}
	m := Map{
		GoVersion: version,
		Key:       o.Key,
		Files:     maps.Clone(o.Files),
		skel:      map[string]string{},
		pkgs:      map[string]*pkgState{},
		ok:        true,
	}
	if m.Files == nil {
		m.Files = map[string]string{}
	}
	for _, f := range files {
		m.skel[f.relRoot] = f.skel
	}
	parallel := o.Parallel
	if parallel <= 0 {
		parallel = 4
	}
	tmp, err := os.MkdirTemp("", "shinsoku-impact-")
	if err != nil {
		return Map{}, fmt.Errorf("learn impact: %w", err)
	}
	defer os.RemoveAll(tmp)
	for i, pkg := range o.Packages {
		st, err := learnPackage(ctx, r, learnIn{
			dir: o.Dir, root: root, pkg: pkg, flags: o.Flags, testFlags: testFlags, tmp: tmp, index: i,
			parallel: parallel, twice: o.Twice, files: files, listed: byImport[pkg], why: closureOpaque(closure[pkg], spawning),
		})
		if err != nil {
			return Map{}, err
		}
		m.pkgs[pkg] = st
	}
	return m, nil
}

type learnIn struct {
	dir, root, pkg, tmp string
	flags, testFlags    []string
	why                 string
	index, parallel     int
	twice               bool
	files               []fileInfo
	listed              *listedPackage
}

func learnPackage(ctx context.Context, r gotest.Runner, in learnIn) (*pkgState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st := &pkgState{dir: ".", funcs: map[string]funcState{}}
	if in.listed == nil {
		st.opaque = true
		st.why = "package is not in the module"
		return st, nil
	}
	rel, why := relOrWhy(in.root, in.listed.Dir)
	if why != "" {
		st.opaque = true
		st.why = why
		return st, nil
	}
	st.dir = rel
	if why = cmp.Or(packageOpaque(in.listed, in.files), in.why); why != "" {
		st.opaque = true
		st.why = why
		st.tests = declaredTests(in.files, rel)
		st.funcs = hashesFor(in.files, rel, nil, nil)
		return st, nil
	}
	bin := filepath.Join(in.tmp, fmt.Sprintf("%d.test", in.index))
	args := append([]string{"test", "-c", "-o", bin, "-cover", "-covermode=set", "-coverpkg=./..."}, in.flags...)
	args = append(args, in.pkg)
	if _, err := r.Run(ctx, in.dir, "go", args...); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		st.opaque = true
		st.why = "test binary build failed: " + oneLine(err)
		st.funcs = hashesFor(in.files, rel, nil, nil)
		return st, nil
	}
	names, err := listBinary(ctx, r, in.listed.Dir, bin)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		st.opaque = true
		st.why = "test list failed: " + oneLine(err)
		st.funcs = hashesFor(in.files, rel, nil, nil)
		return st, nil
	}
	st.tests = names
	covered, seen, skipped, failed, err := runTests(ctx, r, in, bin, names)
	if err != nil {
		return nil, err
	}
	if failed != "" {
		st.opaque = true
		st.why = failed
		st.funcs = hashesFor(in.files, rel, nil, nil)
		return st, nil
	}
	always := slices.Clone(skipped)
	if in.twice {
		second, _, skippedAgain, again, err := runTests(ctx, r, in, bin, names)
		if err != nil {
			return nil, err
		}
		if again != "" {
			st.opaque = true
			st.why = again
			st.funcs = hashesFor(in.files, rel, nil, nil)
			return st, nil
		}
		for _, name := range names {
			if !sameSet(covered[name], second[name]) || slices.Contains(skippedAgain, name) {
				always = append(always, name)
			}
			covered[name] = unionSet(covered[name], second[name])
		}
	}
	idx := map[string]int{}
	for i, name := range names {
		idx[name] = i
	}
	for _, name := range always {
		st.always = append(st.always, idx[name])
	}
	slices.Sort(st.always)
	st.always = slices.Compact(st.always)
	st.funcs = hashesFor(in.files, rel, seen, invert(covered, idx))
	return st, nil
}

func runTests(ctx context.Context, r gotest.Runner, in learnIn, bin string, names []string) (map[string]map[string]bool, map[string]bool, []string, string, error) {
	type one struct {
		name    string
		funcs   map[string]bool
		files   map[string]bool
		skipped bool
		err     error
	}
	out := make([]one, len(names))
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, in.parallel)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed string
	for i, name := range names {
		if pctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		if pctx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			defer func() { <-sem }()
			run, err := runOne(pctx, r, in, bin, name, filepath.Join(in.tmp, fmt.Sprintf("%d-%d.out", in.index, i)))
			mu.Lock()
			out[i] = one{name: name, funcs: run.funcs, files: run.files, skipped: run.skipped, err: err}
			if err != nil && failed == "" && pctx.Err() == nil {
				failed = "test failed while learning: " + name + ": " + oneLine(err)
				cancel()
			}
			mu.Unlock()
		}(i, name)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, "", err
	}
	if failed != "" {
		return nil, nil, nil, failed, nil
	}
	covered := map[string]map[string]bool{}
	seen := map[string]bool{}
	var skipped []string
	for _, item := range out {
		if item.name == "" {
			continue
		}
		if item.err != nil {
			return nil, nil, nil, "test failed while learning: " + item.name + ": " + oneLine(item.err), nil
		}
		covered[item.name] = item.funcs
		for f := range item.files {
			seen[f] = true
		}
		if item.skipped {
			skipped = append(skipped, item.name)
		}
	}
	return covered, seen, skipped, "", nil
}

type oneRun struct {
	funcs, files map[string]bool
	skipped      bool
}

func runOne(ctx context.Context, r gotest.Runner, in learnIn, bin, name, profile string) (oneRun, error) {
	defer os.Remove(profile)
	args := slices.Concat(in.testFlags, []string{"-test.v", "-test.run", "^" + regexp.QuoteMeta(name) + "$", "-test.coverprofile=" + profile})
	out, err := r.Run(ctx, in.listed.Dir, bin, args...)
	if ctx.Err() != nil {
		return oneRun{}, ctx.Err()
	}
	if err != nil {
		return oneRun{}, err
	}
	data, err := os.ReadFile(filepath.Clean(profile))
	if err != nil {
		return oneRun{}, err
	}
	blocks, err := parseProfile(bytes.NewReader(data))
	if err != nil {
		return oneRun{}, err
	}
	funcs, files, err := blocksToFuncs(blocks, in.files)
	if err != nil {
		return oneRun{}, err
	}
	return oneRun{funcs: funcs, files: files, skipped: skipLine(out)}, nil
}

func skipLine(out []byte) bool {
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(strings.TrimSpace(line), "--- SKIP: ") {
			return true
		}
	}
	return false
}

func blocksToFuncs(blocks []block, files []fileInfo) (map[string]bool, map[string]bool, error) {
	funcs := map[string]bool{}
	seen := map[string]bool{}
	for _, b := range blocks {
		f := matchFile(b.file, files)
		if f == nil {
			continue
		}
		seen[f.relRoot] = true
		if b.count <= 0 {
			continue
		}
		id, ok := f.enclose(b.startLine, b.startCol)
		if !ok {
			return nil, nil, fmt.Errorf("covered block %s:%d.%d is outside a function", b.file, b.startLine, b.startCol)
		}
		funcs[id] = true
	}
	return funcs, seen, nil
}

func matchFile(profile string, files []fileInfo) *fileInfo {
	best := -1
	bestLen := -1
	for i := range files {
		if !files[i].match(profile) {
			continue
		}
		n := len(files[i].relMod)
		if len(files[i].relRoot) > n {
			n = len(files[i].relRoot)
		}
		if n > bestLen {
			best, bestLen = i, n
		}
	}
	if best < 0 {
		return nil
	}
	return &files[best]
}

func hashesFor(files []fileInfo, dir string, seen map[string]bool, tests map[string][]int) map[string]funcState {
	out := map[string]funcState{}
	for i := range files {
		f := &files[i]
		own := f.relRoot == dir || path.Dir(f.relRoot) == dir
		if f.test && !own {
			continue
		}
		if !f.test && tests == nil && !own {
			continue
		}
		fileSeen := seen[f.relRoot]
		for _, fn := range f.funcs {
			prev, ok := out[fn.id]
			hash := fn.hash
			empty := fn.empty
			if ok {
				hash = prev.hash
				if prev.hash != fn.hash && len(prev.hash) > len(fn.hash) {
					hash = prev.hash
				}
				empty = prev.empty && fn.empty
			}
			unmapped := empty || !fileSeen
			var idx []int
			if !unmapped {
				idx = append([]int(nil), tests[fn.id]...)
			}
			if f.test {
				unmapped = true
				idx = nil
			}
			out[fn.id] = funcState{hash: hash, tests: idx, unmapped: unmapped, empty: empty}
		}
	}
	return out
}

func invert(covered map[string]map[string]bool, idx map[string]int) map[string][]int {
	out := map[string][]int{}
	names := make([]string, 0, len(covered))
	for name := range covered {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for id := range covered[name] {
			out[id] = append(out[id], idx[name])
		}
	}
	for id := range out {
		slices.Sort(out[id])
		out[id] = slices.Compact(out[id])
	}
	return out
}

func declaredTests(files []fileInfo, dir string) []string {
	var names []string
	seen := map[string]bool{}
	for _, f := range files {
		if !f.test || path.Dir(f.relRoot) != dir {
			continue
		}
		for _, fn := range f.funcs {
			if fn.test && !fn.recv && !seen[fn.name] {
				seen[fn.name] = true
				names = append(names, fn.name)
			}
		}
	}
	slices.Sort(names)
	return names
}

func packageOpaque(pkg *listedPackage, files []fileInfo) string {
	if pkg == nil {
		return "package is not in the module"
	}
	if len(pkg.CgoFiles)+len(pkg.CFiles)+len(pkg.CXXFiles)+len(pkg.MFiles)+len(pkg.FFiles)+len(pkg.SFiles)+len(pkg.SwigFiles)+len(pkg.SwigCXXFiles)+len(pkg.SysoFiles) > 0 {
		return "uses cgo"
	}
	if len(pkg.EmbedFiles)+len(pkg.TestEmbedFiles)+len(pkg.XTestEmbedFiles) > 0 {
		return "contains //go:embed"
	}
	for _, p := range slices.Concat(pkg.Imports, pkg.TestImports, pkg.XTestImports) {
		if forbiddenImport(p) || p == "C" {
			if p == "C" {
				return "uses cgo"
			}
			return "imports " + p
		}
	}
	dir := pkg.Dir
	for i := range files {
		if filepath.Clean(files[i].abs) != "" && path.Dir(files[i].relRoot) != "." && !strings.HasPrefix(files[i].abs, dir) && filepath.Dir(files[i].abs) != dir {
			continue
		}
		if filepath.Dir(files[i].abs) != dir {
			continue
		}
		if files[i].opaque != "" {
			return files[i].opaque
		}
	}
	return ""
}

func goflagsTestFlags(ctx context.Context, r gotest.Runner, dir string) ([]string, error) {
	out, err := r.Run(ctx, dir, "go", "env", "GOFLAGS")
	if err != nil {
		return nil, fmt.Errorf("learn impact: go env GOFLAGS: %w", err)
	}
	flags, err := gotest.GOFLAGSBinaryFlags(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("learn impact: %w", err)
	}
	return flags, nil
}

func goVersion(ctx context.Context, r gotest.Runner, dir string) (string, error) {
	out, err := r.Run(ctx, dir, "go", "env", "GOVERSION")
	if err != nil {
		return "", fmt.Errorf("learn impact: go env GOVERSION: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("learn impact: empty go version")
	}
	return v, nil
}

type listedPackage struct {
	ImportPath      string
	Name            string
	Dir             string
	ForTest         string
	Standard        bool
	DepOnly         bool
	Deps            []string
	GoFiles         []string
	CgoFiles        []string
	CFiles          []string
	CXXFiles        []string
	MFiles          []string
	HFiles          []string
	FFiles          []string
	SFiles          []string
	SwigFiles       []string
	SwigCXXFiles    []string
	SysoFiles       []string
	TestGoFiles     []string
	XTestGoFiles    []string
	EmbedFiles      []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
	Imports         []string
	TestImports     []string
	XTestImports    []string
	Module          *struct {
		Path string
		Dir  string
		Main bool
	}
}

func listModule(ctx context.Context, r gotest.Runner, dir string, flags []string) ([]listedPackage, map[string][]string, []listedPackage, error) {
	args := append([]string{"list", "-json", "-deps", "-test"}, flags...)
	args = append(args, "./...")
	out, err := r.Run(ctx, dir, "go", args...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("learn impact: go list: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs, deps []listedPackage
	closure := map[string][]string{}
	for {
		var p listedPackage
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("learn impact: go list: %w", err)
		}
		if p.ForTest != "" {
			closure[p.ForTest] = append(closure[p.ForTest], p.Deps...)
			continue
		}
		if p.DepOnly && !p.Standard && p.ImportPath != "" {
			deps = append(deps, p)
		}
		if p.Standard || p.DepOnly || p.ImportPath == "" || strings.Contains(p.ImportPath, " ") || (p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test")) {
			continue
		}
		closure[p.ImportPath] = append(closure[p.ImportPath], p.Deps...)
		pkgs = append(pkgs, p)
	}
	for k, deps := range closure {
		for i, d := range deps {
			deps[i], _, _ = strings.Cut(d, " ")
		}
		slices.Sort(deps)
		closure[k] = slices.Compact(deps)
	}
	return pkgs, closure, deps, nil
}

func spawningPackages(pkgs []listedPackage, files []fileInfo) map[string]bool {
	byDir := map[string]string{}
	for _, p := range pkgs {
		byDir[p.Dir] = p.ImportPath
	}
	out := map[string]bool{}
	for _, f := range files {
		if pkg, ok := byDir[filepath.Dir(f.abs)]; ok && f.spawns && !f.test {
			out[pkg] = true
		}
	}
	return out
}

func dependencySpawns(p listedPackage) bool {
	if _, wrapper := processStarters[p.ImportPath]; wrapper {
		return false
	}
	for _, name := range slices.Concat(p.GoFiles, p.CgoFiles) {
		if fileStartsProcess(filepath.Join(p.Dir, name)) {
			return true
		}
	}
	return false
}

func closureOpaque(deps []string, spawning map[string]bool) string {
	for _, d := range deps {
		switch {
		case d == "os/exec":
			return "depends on os/exec, so a test may run code in a child process"
		case spawning[d]:
			return "depends on " + d + ", which starts a process"
		}
	}
	return ""
}

func readTree(root, dir string, pkgs []listedPackage) ([]fileInfo, map[string]*listedPackage, error) {
	byImport := map[string]*listedPackage{}
	var files []fileInfo
	seen := map[string]bool{}
	for i := range pkgs {
		p := &pkgs[i]
		byImport[p.ImportPath] = p
		modDir := dir
		if p.Module != nil && p.Module.Dir != "" {
			modDir = p.Module.Dir
		}
		names := slices.Concat(p.GoFiles, p.CgoFiles, p.TestGoFiles, p.XTestGoFiles)
		for _, name := range names {
			abs := filepath.Join(p.Dir, name)
			if seen[abs] {
				continue
			}
			seen[abs] = true
			relRoot, err := relSlash(root, abs)
			if err != nil {
				return nil, nil, fmt.Errorf("learn impact: %w", err)
			}
			relMod, err := relSlash(modDir, abs)
			if err != nil {
				relMod = relRoot
			}
			src, err := os.ReadFile(filepath.Clean(abs))
			if err != nil {
				return nil, nil, fmt.Errorf("learn impact: read %s: %w", relRoot, err)
			}
			info, err := analyze(abs, relRoot, relMod, src)
			if err != nil {
				return nil, nil, fmt.Errorf("learn impact: parse %s: %w", relRoot, err)
			}
			files = append(files, info)
		}
	}
	return files, byImport, nil
}

func listBinary(ctx context.Context, r gotest.Runner, dir, bin string) ([]string, error) {
	out, err := r.Run(ctx, dir, bin, "-test.list", "^(Test|Fuzz|Example)")
	if err != nil {
		return nil, err
	}
	var names []string
	seen := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		name := strings.TrimSpace(line)
		if name == "" || strings.ContainsAny(name, " \t") || seen[name] {
			continue
		}
		if strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example") {
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func relSlash(root, abs string) (string, error) {
	rel, err := filepath.Rel(resolved(root), resolved(abs))
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside %s", abs, root)
	}
	return filepath.ToSlash(rel), nil
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func runnerWithEnv(r gotest.Runner, env []string) gotest.Runner {
	if len(env) == 0 || r == nil {
		return r
	}
	kv := map[string]string{}
	for _, e := range env {
		k, v, ok := strings.Cut(e, "=")
		if !ok || k == "" {
			continue
		}
		kv[k] = v
	}
	if w, ok := r.(withEnv); ok {
		return w.WithEnv(kv)
	}
	return r
}

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func unionSet(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func oneLine(err error) string {
	s := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func relOrWhy(root, dir string) (string, string) {
	rel, err := relSlash(root, dir)
	if err != nil {
		return "", err.Error()
	}
	return rel, ""
}
