package gotest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/vxc/kit/load"
)

var errUnsure = errors.New("unsure")

var nativeEnvNames = []string{"GOOS", "GOARCH", "CGO_ENABLED", "GOVERSION", "GOFLAGS", "GOWORK", "GOMOD", "GOROOT", "GOHOSTOS", "GOHOSTARCH"}

func (g *Go) nativeList(ctx context.Context, dir string, patterns []string) ([]listedPackage, string) {
	run, flags := g.run, []string(nil)
	if l, ok := run.(listing); ok {
		run, flags = l.inner, l.flags
	}
	l, real, why := openNative(ctx, run, dir, flags)
	if why == "" && l.mod.local {
		why = "go.mod replaces a module by a folder"
	}
	if why != "" {
		return nil, why
	}
	roots, why := l.match(real, orAll(patterns))
	if why != "" {
		return nil, why
	}
	return l.list(slices.Sorted(slices.Values(roots)))
}

// NativePackages answers go list of folder patterns from the files of the main module, plus the external packages they import.
// why is not empty when in doubt.
func NativePackages(ctx context.Context, run Runner, dir string, flags, patterns []string) (pkgs, external []string, why string) {
	l, real, why := openNative(ctx, run, dir, flags)
	if why != "" {
		return nil, nil, why
	}
	l.embeds = true
	roots, why := l.match(real, orAll(patterns))
	if why != "" {
		return nil, nil, why
	}
	if len(roots) == 0 {
		return nil, nil, "no package matches"
	}
	if _, why := l.list(roots); why != "" {
		return nil, nil, why
	}
	return roots, slices.Sorted(maps.Keys(l.external)), ""
}

func openNative(ctx context.Context, run Runner, dir string, flags []string) (*nativeLoader, string, string) {
	out, err := run.Run(ctx, dir, "go", append([]string{"env", "-json"}, nativeEnvNames...)...)
	if err != nil {
		return nil, "", "go env failed"
	}
	var env map[string]string
	if json.Unmarshal(out, &env) != nil {
		return nil, "", "go env output unreadable"
	}
	tags, why := newBuildTags(env, flags)
	if why != "" {
		return nil, "", why
	}
	m, why := openModule(env)
	if why != "" {
		return nil, "", why
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, "", "the step folder cannot be resolved"
	}
	return &nativeLoader{mod: m, tags: tags, goroot: env["GOROOT"], pkgs: map[string]*nativePackage{}, std: map[string]bool{}, external: map[string]bool{}}, real, ""
}

type buildTags struct {
	goos, goarch string
	cgo          bool
	release      int
	extra        map[string]bool
	tags         map[string]bool
}

func newBuildTags(env map[string]string, flags []string) (buildTags, string) {
	if w := env["GOWORK"]; w != "" && w != "off" {
		return buildTags{}, "a workspace is active"
	}
	minor, ok := releaseMinor(env["GOVERSION"])
	if !ok {
		return buildTags{}, "the go version is not a release"
	}
	t := buildTags{goos: env["GOOS"], goarch: env["GOARCH"], cgo: env["CGO_ENABLED"] == "1", release: minor, extra: map[string]bool{}, tags: map[string]bool{}}
	if host := env["GOHOSTOS"]; t.cgo && host != "" && (host != t.goos || env["GOHOSTARCH"] != t.goarch) {
		return buildTags{}, "cgo is on for a cross target"
	}
	if strings.ContainsAny(env["GOFLAGS"], `'"`) {
		return buildTags{}, "GOFLAGS is quoted"
	}
	for _, words := range [][]string{strings.Fields(env["GOFLAGS"]), flags} {
		if why := t.addFlags(words); why != "" {
			return buildTags{}, why
		}
	}
	return t, ""
}

func releaseMinor(version string) (int, bool) {
	rest, ok := strings.CutPrefix(version, "go1.")
	if !ok {
		return 0, false
	}
	digits, _, _ := strings.Cut(rest, ".")
	n, err := strconv.Atoi(digits)
	return n, err == nil && n > 0
}

func (t *buildTags) addFlags(words []string) string {
	for i := 0; i < len(words); i++ {
		name, value, hasValue := strings.Cut(strings.TrimLeft(words[i], "-"), "=")
		if !strings.HasPrefix(words[i], "-") {
			return "a build flag is not a flag"
		}
		switch name {
		case "race", "msan", "asan":
			if hasValue && value != "true" {
				return "a build flag has a value"
			}
			t.extra[name] = true
		case "tags", "mod":
			if !hasValue {
				if i+1 >= len(words) {
					return "a build flag has no value"
				}
				i++
				value = words[i]
			}
			if name == "mod" {
				if value == "vendor" {
					return "the build uses vendored code"
				}
				continue
			}
			tags, ok := splitTags(value)
			if !ok {
				return "a -tags value has an unterminated quote"
			}
			t.tags = map[string]bool{}
			for _, tag := range tags {
				t.tags[tag] = true
			}
		default:
			return "the build flag -" + name + " changes the listing"
		}
	}
	return ""
}

func splitTags(value string) ([]string, bool) {
	if !strings.ContainsAny(value, " '") {
		var tags []string
		for tag := range strings.SplitSeq(value, ",") {
			if tag != "" {
				tags = append(tags, tag)
			}
		}
		return tags, true
	}
	var fields []string
	for value != "" {
		value = strings.TrimLeft(value, " \t\n\r")
		if value == "" {
			break
		}
		if value[0] == '"' || value[0] == '\'' {
			end := strings.IndexByte(value[1:], value[0])
			if end < 0 {
				return nil, false
			}
			fields = append(fields, value[1:1+end])
			value = value[end+2:]
			continue
		}
		end := strings.IndexAny(value, " \t\n\r")
		if end < 0 {
			end = len(value)
		}
		fields = append(fields, value[:end])
		value = value[end:]
	}
	return fields, true
}

func (t buildTags) match(name string) (bool, error) {
	switch {
	case name == "boringcrypto" || strings.HasPrefix(name, "goexperiment."):
		return false, errUnsure
	case name == "cgo":
		return t.cgo || t.tags[name], nil
	case name == t.goos || name == t.goarch || name == "gc":
		return true, nil
	case name == "linux" && t.goos == "android", name == "solaris" && t.goos == "illumos", name == "darwin" && t.goos == "ios":
		return true, nil
	case name == "unix":
		return unixOS[t.goos] || t.tags[name], nil
	case t.extra[name] || t.tags[name]:
		return true, nil
	}
	if rest, ok := strings.CutPrefix(name, "go1."); ok {
		n, err := strconv.Atoi(rest)
		if err != nil || strconv.Itoa(n) != rest {
			return false, errUnsure
		}
		return n >= 1 && n <= t.release, nil
	}
	if strings.Contains(name, ".") {
		return false, errUnsure
	}
	return false, nil
}

func (t buildTags) eval(x constraint.Expr) (bool, error) {
	var unsure error
	ok := x.Eval(func(tag string) bool {
		got, err := t.match(tag)
		if err != nil {
			unsure = err
		}
		return got
	})
	return ok, unsure
}

func (t buildTags) goodOSArchFile(name string) (bool, error) {
	name, _, _ = strings.Cut(name, ".")
	i := strings.Index(name, "_")
	if i < 0 {
		return true, nil
	}
	l := strings.Split(name[i:], "_")
	if n := len(l); n > 0 && l[n-1] == "test" {
		l = l[:n-1]
	}
	n := len(l)
	if n >= 2 && knownOS[l[n-2]] && knownArch[l[n-1]] {
		arch, err := t.match(l[n-1])
		if err != nil || !arch {
			return false, err
		}
		return t.match(l[n-2])
	}
	if n >= 1 && (knownOS[l[n-1]] || knownArch[l[n-1]]) {
		return t.match(l[n-1])
	}
	return true, nil
}

type module struct {
	path, root string
	requires   []string
	local      bool
}

func (m module) requiresPath(imp string) bool {
	return slices.ContainsFunc(m.requires, func(r string) bool { return imp == r || strings.HasPrefix(imp, r+"/") })
}

func openModule(env map[string]string) (module, string) {
	gomod := env["GOMOD"]
	if gomod == "" || gomod == os.DevNull || filepath.Base(gomod) != "go.mod" {
		return module{}, "no main module go.mod"
	}
	data, err := os.ReadFile(filepath.Clean(gomod))
	if err != nil {
		return module{}, "go.mod unreadable"
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(gomod))
	if err != nil {
		return module{}, "the module folder cannot be resolved"
	}
	m := module{root: root}
	block := ""
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "//")
		words := strings.Fields(line)
		switch {
		case len(words) == 0:
			continue
		case block != "" && words[0] == ")":
			block = ""
			continue
		case block == "" && len(words) == 2 && words[1] == "(":
			block = words[0]
			continue
		}
		verb := block
		if verb == "" {
			verb, words = words[0], words[1:]
		}
		switch verb {
		case "module":
			if len(words) != 1 || m.path != "" {
				return module{}, "go.mod module line unreadable"
			}
			p, err := strconv.Unquote(words[0])
			if err != nil {
				p = words[0]
			}
			m.path = p
		case "replace":
			i := slices.Index(words, "=>")
			if i < 0 || i+1 >= len(words) {
				return module{}, "go.mod replace line unreadable"
			}
			m.local = m.local || localPath(strings.Trim(words[i+1], "\"`"))
		case "require":
			if len(words) > 0 {
				m.requires = append(m.requires, words[0])
			}
		case "go", "toolchain", "exclude", "retract", "godebug", "tool":
		default:
			return module{}, "go.mod has the " + verb + " directive"
		}
	}
	if m.path == "" {
		return module{}, "go.mod names no module"
	}
	if fi, err := os.Stat(filepath.Join(m.root, "vendor")); err == nil && fi.IsDir() {
		return module{}, "the module has a vendor folder"
	}
	if why := requiredBack(m); why != "" {
		return module{}, why
	}
	return m, ""
}

func localPath(t string) bool {
	return strings.HasPrefix(t, ".") || strings.HasPrefix(t, "/") || strings.HasPrefix(t, `\`) || (len(t) > 1 && t[1] == ':')
}

func requiredBack(m module) string {
	f, err := os.Open(filepath.Join(m.root, "go.sum"))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		return "go.sum unreadable"
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if mod, _, _ := strings.Cut(s.Text(), " "); mod == m.path || strings.HasPrefix(mod, m.path+"/") {
			return "a dependency requires the main module"
		}
	}
	if s.Err() != nil {
		return "go.sum unreadable"
	}
	return ""
}

type nativePackage struct {
	importPath, dir, name         string
	goFiles, testFiles, xtestFile []string
	imports, testImports          []string
	xtestImports                  []string
}

type nativeLoader struct {
	mod  module
	tags buildTags
	pkgs map[string]*nativePackage

	goroot   string
	std      map[string]bool
	external map[string]bool
	embeds   bool
}

func (l *nativeLoader) match(dir string, patterns []string) ([]string, string) {
	var roots []string
	for _, p := range patterns {
		wild := strings.HasSuffix(p, "/...") || p == "..."
		if !wild && strings.HasSuffix(p, "...") {
			return nil, "the pattern " + p + " is not a folder pattern"
		}
		base := strings.TrimSuffix(strings.TrimSuffix(p, "..."), "/")
		if base == "" {
			base = "."
		}
		if (base != "." && !strings.HasPrefix(base, "./")) || strings.Contains(base, "...") || slices.Contains(strings.Split(base, "/"), "..") {
			return nil, "the pattern " + p + " is not a folder pattern"
		}
		abs := filepath.Join(dir, filepath.FromSlash(base))
		ip, ok := l.importPath(abs)
		if !ok {
			return nil, "the pattern " + p + " is outside the main module"
		}
		if !wild {
			pkg, why := l.load(ip)
			if why != "" {
				return nil, why
			}
			if pkg == nil {
				return nil, "the pattern " + p + " matches no package"
			}
			roots = append(roots, ip)
			continue
		}
		found, why := l.walk(abs)
		if why != "" {
			return nil, why
		}
		roots = append(roots, found...)
	}
	seen := map[string]bool{}
	return slices.DeleteFunc(roots, func(r string) bool {
		again := seen[r]
		seen[r] = true
		return again
	}), ""
}

func (l *nativeLoader) importPath(abs string) (string, bool) {
	rel, err := filepath.Rel(l.mod.root, abs)
	if err != nil || outside(rel) {
		return "", false
	}
	if rel == "." {
		return l.mod.path, true
	}
	return l.mod.path + "/" + filepath.ToSlash(rel), true
}

func (l *nativeLoader) walk(base string) ([]string, string) {
	var found []string
	why := ""
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			why = "a folder is unreadable"
			return filepath.SkipAll
		}
		if !d.IsDir() {
			return nil
		}
		if p != base {
			elem := d.Name()
			if strings.HasPrefix(elem, ".") || strings.HasPrefix(elem, "_") || elem == "testdata" {
				return filepath.SkipDir
			}
			if elem == "vendor" {
				why = "a vendor folder is in the tree"
				return filepath.SkipAll
			}
			if fi, err := os.Stat(filepath.Join(p, "go.mod")); err == nil && !fi.IsDir() {
				return filepath.SkipDir
			}
		}
		ip, _ := l.importPath(p)
		pkg, w := l.load(ip)
		if w != "" {
			why = w
			return filepath.SkipAll
		}
		if pkg != nil {
			found = append(found, ip)
		}
		return nil
	})
	if err != nil && why == "" {
		why = "a folder is unreadable"
	}
	return found, why
}

func (l *nativeLoader) folder(importPath string) (string, bool) {
	if importPath == l.mod.path {
		return l.mod.root, true
	}
	rest, ok := strings.CutPrefix(importPath, l.mod.path+"/")
	if !ok {
		return "", false
	}
	dir := l.mod.root
	for elem := range strings.SplitSeq(rest, "/") {
		dir = filepath.Join(dir, elem)
		if fi, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !fi.IsDir() {
			return "", false
		}
	}
	return dir, true
}

var otherSources = map[string]bool{
	".c": true, ".cc": true, ".cpp": true, ".cxx": true, ".m": true, ".h": true, ".hh": true, ".hpp": true, ".hxx": true,
	".f": true, ".F": true, ".for": true, ".f90": true, ".s": true, ".S": true, ".sx": true, ".swig": true, ".swigcxx": true, ".syso": true,
}

func (l *nativeLoader) load(importPath string) (*nativePackage, string) {
	if p, ok := l.pkgs[importPath]; ok {
		return p, ""
	}
	dir, ok := l.folder(importPath)
	if !ok {
		return nil, "the import " + importPath + " is in a nested module"
	}
	p, why := l.scan(importPath, dir)
	if why != "" {
		return nil, why
	}
	l.pkgs[importPath] = p
	return p, ""
}

func (l *nativeLoader) scan(importPath, dir string) (*nativePackage, string) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		return nil, "the folder of " + importPath + " is unreadable"
	}
	p := &nativePackage{importPath: importPath, dir: dir}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		ext := path.Ext(name)
		if e.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.IsDir() {
				continue
			}
			if ext == ".go" || otherSources[ext] {
				return nil, "a source file of " + importPath + " is a symlink"
			}
		}
		if otherSources[ext] {
			return nil, importPath + " has non-Go sources"
		}
		if ext != ".go" {
			continue
		}
		good, err := l.tags.goodOSArchFile(name)
		if err != nil {
			return nil, "a file name of " + importPath + " uses an uncertain tag"
		}
		if !good {
			continue
		}
		why := l.addFile(p, fset, filepath.Join(dir, name), name)
		if why != "" {
			return nil, why
		}
	}
	if len(p.goFiles)+len(p.testFiles)+len(p.xtestFile) == 0 {
		return nil, ""
	}
	return p, ""
}

func (l *nativeLoader) addFile(p *nativePackage, fset *token.FileSet, file, name string) string {
	src, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return name + " is unreadable"
	}
	ok, why := l.shouldBuild(src)
	if why != "" {
		return name + ": " + why
	}
	if !ok {
		return ""
	}
	f, err := parser.ParseFile(fset, file, src, parser.ImportsOnly)
	if err != nil {
		return name + " has a syntax error in its header"
	}
	pkg := f.Name.Name
	if pkg == "documentation" {
		return ""
	}
	isTest := strings.HasSuffix(name, "_test.go")
	isXTest := false
	if isTest && strings.HasSuffix(pkg, "_test") && p.name != pkg {
		isXTest = true
		pkg = strings.TrimSuffix(pkg, "_test")
	}
	if p.name == "" {
		p.name = pkg
	} else if pkg != p.name {
		return p.importPath + " holds two packages"
	}
	var imports []string
	for _, imp := range f.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return name + " has an unreadable import"
		}
		switch {
		case ip == "C":
			return name + " uses cgo"
		case ip == "embed":
			if !l.embeds {
				return name + " may embed files"
			}
			if why := embedsResolve(filepath.Dir(file), name, src); why != "" {
				return why
			}
		case strings.HasPrefix(ip, ".") || strings.HasPrefix(ip, "/"):
			return name + " has a relative import"
		}
		imports = append(imports, ip)
	}
	switch {
	case isXTest:
		p.xtestFile = append(p.xtestFile, name)
		p.xtestImports = append(p.xtestImports, imports...)
	case isTest:
		p.testFiles = append(p.testFiles, name)
		p.testImports = append(p.testImports, imports...)
	default:
		p.goFiles = append(p.goFiles, name)
		p.imports = append(p.imports, imports...)
	}
	return ""
}

func embedsResolve(dir, name string, src []byte) string {
	var patterns []string
	for line := range bytes.Lines(src) {
		_, args, found := bytes.Cut(line, []byte("//go:embed"))
		if !found {
			continue
		}
		if bytes.ContainsAny(args, "\"`") || !bytes.HasPrefix(line, []byte("//go:embed ")) {
			return name + " has an embed directive go may read another way"
		}
		patterns = append(patterns, strings.Fields(string(args))...)
	}
	if _, err := load.ResolveEmbedPatterns(dir, patterns); err != nil {
		return name + " embeds files go may refuse"
	}
	return ""
}

func (l *nativeLoader) shouldBuild(src []byte) (bool, string) {
	trimmed, goBuild, binaryOnly, err := fileHeader(src)
	switch {
	case err != nil:
		return false, "more than one //go:build line"
	case binaryOnly:
		return false, "a binary-only package"
	case goBuild != nil:
		x, err := constraint.Parse(string(goBuild))
		if err != nil {
			return false, "an unreadable //go:build line"
		}
		ok, err := l.tags.eval(x)
		if err != nil {
			return false, "an uncertain build tag"
		}
		return ok, ""
	}
	ok := true
	for line := range bytes.Lines(trimmed) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("//")) || !bytes.Contains(line, []byte("+build")) {
			continue
		}
		text := string(line)
		if !constraint.IsPlusBuild(text) {
			continue
		}
		x, err := constraint.Parse(text)
		if err != nil {
			continue
		}
		good, err := l.tags.eval(x)
		if err != nil {
			return false, "an uncertain build tag"
		}
		ok = ok && good
	}
	return ok, ""
}

var errTwoGoBuild = errors.New("multiple //go:build comments")

func fileHeader(content []byte) (trimmed, goBuild []byte, binaryOnly bool, err error) {
	end := 0
	p := content
	ended, inSlashStar := false, false
Lines:
	for len(p) > 0 {
		line := p
		if i := bytes.IndexByte(line, '\n'); i >= 0 {
			line, p = line[:i], p[i+1:]
		} else {
			p = p[len(p):]
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 && !ended {
			end = len(content) - len(p)
			continue
		}
		if !bytes.HasPrefix(line, []byte("//")) {
			ended = true
		}
		if !inSlashStar && isGoBuildLine(line) {
			if goBuild != nil {
				return nil, nil, false, errTwoGoBuild
			}
			goBuild = line
		}
		if !inSlashStar && bytes.Equal(line, []byte("//go:binary-only-package")) {
			binaryOnly = true
		}
	Comments:
		for len(line) > 0 {
			if inSlashStar {
				if i := bytes.Index(line, []byte("*/")); i >= 0 {
					inSlashStar = false
					line = bytes.TrimSpace(line[i+2:])
					continue Comments
				}
				continue Lines
			}
			if bytes.HasPrefix(line, []byte("//")) {
				continue Lines
			}
			if bytes.HasPrefix(line, []byte("/*")) {
				inSlashStar = true
				line = bytes.TrimSpace(line[2:])
				continue Comments
			}
			break Lines
		}
	}
	return content[:end], goBuild, binaryOnly, nil
}

func isGoBuildLine(line []byte) bool {
	rest, ok := bytes.CutPrefix(line, []byte("//go:build"))
	if !ok {
		return false
	}
	return len(rest) == 0 || len(bytes.TrimSpace(rest)) < len(rest)
}

func (l *nativeLoader) list(roots []string) ([]listedPackage, string) {
	matched := map[string]bool{}
	for _, r := range roots {
		matched[r] = true
	}
	deps := map[string][]string{}
	var closure func(ip string) ([]string, string)
	visiting := map[string]bool{}
	closure = func(ip string) ([]string, string) {
		if d, ok := deps[ip]; ok {
			return d, ""
		}
		if visiting[ip] {
			return nil, "an import cycle through " + ip
		}
		visiting[ip] = true
		set := map[string]bool{}
		for _, imp := range l.pkgs[ip].imports {
			got, why := l.reach(ip, imp, closure)
			if why != "" {
				return nil, why
			}
			for _, d := range got {
				set[d] = true
			}
		}
		deps[ip] = slices.Sorted(func(yield func(string) bool) {
			for d := range set {
				if !yield(d) {
					return
				}
			}
		})
		return deps[ip], ""
	}
	listed := map[string]bool{}
	var out []listedPackage
	add := func(ip string) string {
		if listed[ip] {
			return ""
		}
		listed[ip] = true
		d, why := closure(ip)
		if why != "" {
			return why
		}
		p := l.pkgs[ip]
		out = append(out, listedPackage{ImportPath: ip, Name: p.name, Dir: p.dir, DepOnly: !matched[ip], Deps: d,
			GoFiles: p.goFiles, TestGoFiles: p.testFiles, XTestGoFiles: p.xtestFile})
		return ""
	}
	for _, r := range roots {
		p := l.pkgs[r]
		testDeps := map[string]bool{r: true}
		for i, imp := range slices.Concat(p.imports, p.testImports, p.xtestImports) {
			got, why := l.reach(r, imp, closure)
			if why != "" {
				return nil, why
			}
			if i >= len(p.imports) && i < len(p.imports)+len(p.testImports) && slices.Contains(got, r) {
				return nil, "a test of " + r + " imports a package that imports it"
			}
			for _, d := range got {
				testDeps[d] = true
			}
		}
		for d := range testDeps {
			if why := add(d); why != "" {
				return nil, why
			}
		}
		if len(p.testFiles)+len(p.xtestFile) > 0 {
			out = append(out, listedPackage{ImportPath: r + ".test", Name: "main", Dir: p.dir, Deps: slices.Sorted(func(yield func(string) bool) {
				for d := range testDeps {
					if !yield(d) {
						return
					}
				}
			})})
		}
	}
	return out, ""
}

func (l *nativeLoader) reach(from, imp string, closure func(string) ([]string, string)) ([]string, string) {
	if imp != l.mod.path && !strings.HasPrefix(imp, l.mod.path+"/") {
		return nil, l.outside(from, imp)
	}
	if _, inMain := l.folder(imp); !inMain {
		if !l.mod.requiresPath(imp) {
			return nil, "the import " + imp + " is in a nested module that go.mod does not require"
		}
		return nil, l.outside(from, imp)
	}
	p, why := l.load(imp)
	if why != "" {
		return nil, why
	}
	if p == nil {
		return nil, "the import " + imp + " has no package in the main module"
	}
	if p.name == "main" && imp != from {
		return nil, "a package imports the program " + imp
	}
	if !internalAllowed(from, imp) {
		return nil, "an import of " + imp + " is not allowed"
	}
	d, why := closure(imp)
	if why != "" {
		return nil, why
	}
	return append([]string{imp}, d...), ""
}

func (l *nativeLoader) outside(from, imp string) string {
	first, _, _ := strings.Cut(imp, "/")
	if first == "internal" || first == "vendor" || !internalAllowed(from, imp) {
		return "an import of " + imp + " is not allowed"
	}
	if strings.Contains(first, ".") {
		if !l.mod.requiresPath(imp) {
			return "the import " + imp + " is not required by go.mod"
		}
		l.external[imp] = true
		return ""
	}
	ok, seen := l.std[imp]
	if !seen {
		fi, err := os.Stat(filepath.Join(l.goroot, "src", filepath.FromSlash(imp)))
		ok = l.goroot != "" && err == nil && fi.IsDir()
		l.std[imp] = ok
	}
	if !ok {
		return "the import " + imp + " is not in the standard library"
	}
	return ""
}

func internalAllowed(from, imp string) bool {
	var parent string
	switch {
	case strings.HasSuffix(imp, "/internal"):
		parent = strings.TrimSuffix(imp, "/internal")
	case strings.Contains(imp, "/internal/"):
		parent = imp[:strings.LastIndex(imp, "/internal/")]
	default:
		return true
	}
	return from == parent || strings.HasPrefix(from, parent+"/")
}

var knownOS = setOf("aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js", "linux", "nacl",
	"netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos")

var unixOS = setOf("aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "linux", "netbsd",
	"openbsd", "solaris")

var knownArch = setOf("386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips", "mipsle", "mips64",
	"mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le", "riscv", "riscv64", "s390", "s390x", "sparc",
	"sparc64", "wasm")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
