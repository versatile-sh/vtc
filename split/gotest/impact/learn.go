package impact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/shinsoku/split/gotest"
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
	listed, err := listModule(ctx, r, o.Dir, o.Flags)
	if err != nil {
		return Map{}, err
	}
	files, byImport, err := readTree(root, o.Dir, listed)
	if err != nil {
		return Map{}, err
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
			dir: o.Dir, root: root, pkg: pkg, flags: o.Flags, tmp: tmp, index: i,
			parallel: parallel, twice: o.Twice, files: files, listed: byImport[pkg],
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
	flags               []string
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
	rel, err := relSlash(in.root, in.listed.Dir)
	if err != nil {
		st.opaque = true
		st.why = err.Error()
		return st, nil
	}
	st.dir = rel
	if why := packageOpaque(in.listed, in.files); why != "" {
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
	covered, seen, failed, err := runTests(ctx, r, in, bin, names)
	if err != nil {
		return nil, err
	}
	if failed != "" {
		st.opaque = true
		st.why = failed
		st.funcs = hashesFor(in.files, rel, nil, nil)
		return st, nil
	}
	var always []string
	if in.twice {
		second, _, again, err := runTests(ctx, r, in, bin, names)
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
			if !sameSet(covered[name], second[name]) {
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
	st.funcs = hashesFor(in.files, rel, seen, invert(covered, idx))
	return st, nil
}

func runTests(ctx context.Context, r gotest.Runner, in learnIn, bin string, names []string) (map[string]map[string]bool, map[string]bool, string, error) {
	type one struct {
		name  string
		funcs map[string]bool
		files map[string]bool
		err   error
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
			funcs, files, err := runOne(pctx, r, in.listed.Dir, bin, name, filepath.Join(in.tmp, fmt.Sprintf("%d-%d.out", in.index, i)), in.files)
			mu.Lock()
			out[i] = one{name: name, funcs: funcs, files: files, err: err}
			if err != nil && failed == "" && pctx.Err() == nil {
				failed = "test failed while learning: " + name + ": " + oneLine(err)
				cancel()
			}
			mu.Unlock()
		}(i, name)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, "", err
	}
	if failed != "" {
		return nil, nil, failed, nil
	}
	covered := map[string]map[string]bool{}
	seen := map[string]bool{}
	for _, item := range out {
		if item.name == "" {
			continue
		}
		if item.err != nil {
			return nil, nil, "test failed while learning: " + item.name + ": " + oneLine(item.err), nil
		}
		covered[item.name] = item.funcs
		for f := range item.files {
			seen[f] = true
		}
	}
	return covered, seen, "", nil
}

func runOne(ctx context.Context, r gotest.Runner, dir, bin, name, profile string, files []fileInfo) (map[string]bool, map[string]bool, error) {
	defer os.Remove(profile)
	_, err := r.Run(ctx, dir, bin, "-test.run", "^"+regexp.QuoteMeta(name)+"$", "-test.coverprofile="+profile)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		return nil, nil, err
	}
	blocks, err := parseProfile(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	return blocksToFuncs(blocks, files)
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
	Dir             string
	ForTest         string
	Standard        bool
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

func listModule(ctx context.Context, r gotest.Runner, dir string, flags []string) ([]listedPackage, error) {
	args := append([]string{"list", "-json"}, flags...)
	args = append(args, "./...")
	out, err := r.Run(ctx, dir, "go", args...)
	if err != nil {
		return nil, fmt.Errorf("learn impact: go list: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var pkgs []listedPackage
	for {
		var p listedPackage
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			return pkgs, nil
		}
		if err != nil {
			return nil, fmt.Errorf("learn impact: go list: %w", err)
		}
		if p.Standard || p.ForTest != "" || p.ImportPath == "" || strings.Contains(p.ImportPath, " ") {
			continue
		}
		pkgs = append(pkgs, p)
	}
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
			src, err := os.ReadFile(abs)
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
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside %s", abs, root)
	}
	return filepath.ToSlash(rel), nil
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
	return envRunner{base: os.Environ(), extra: env}
}

type envRunner struct {
	base  []string
	extra []string
}

func (e envRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.base...), e.extra...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, oneLine(errors.New(stderr.String())))
	}
	return out, nil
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
