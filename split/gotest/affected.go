package gotest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Affected is what a change reaches: All, or the listed packages it reaches (none means unaffected) and the Others it
// leaves out, and Reason in words.
type Affected struct {
	All      bool
	Packages []string
	Others   []string
	Reason   string
}

// AffectedJSON is the -json flag of Affected's go list -deps -test: only the fields it decodes, so go skips its staleness build.
const AffectedJSON = "-json=ImportPath,Name,Dir,Standard,DepOnly,ForTest,Deps,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles,TestGoFiles,XTestGoFiles"

type listedPackage struct {
	ImportPath      string
	Name            string
	Dir             string
	Standard        bool
	DepOnly         bool
	ForTest         string
	Deps            []string
	EmbedFiles      []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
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
}

var moduleFiles = []string{"go.mod", "go.sum", "go.work", "go.work.sum"}

// Affected maps changed files to the packages of patterns they reach, read from the main module's files or else through go
// list -deps -test, a test file its own only; strict maps only a .go file of a package folder and its embedders, else All.
func (g *Go) Affected(ctx context.Context, root, dir string, patterns, changed []string, strict bool) Affected {
	if len(changed) == 0 {
		return Affected{Reason: "no changed file"}
	}
	for _, f := range changed {
		switch {
		case slices.Contains(moduleFiles, path.Base(f)):
			return Affected{All: true, Reason: f + " changed, which can change every package"}
		case f == "vendor" || strings.HasPrefix(f, "vendor/") || strings.Contains(f, "/vendor/"):
			return Affected{All: true, Reason: f + " is vendored code"}
		case f == ".." || strings.HasPrefix(f, "../"):
			return Affected{All: true, Reason: f + " is outside the project"}
		}
	}
	pkgs, why := g.nativeList(ctx, dir, patterns)
	g.oracle(ctx, root, dir, patterns, pkgs, why)
	if why == "" {
		return affectedBy(root, pkgs, changed, strict)
	}
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list", "-deps", "-test", AffectedJSON}, orAll(patterns)...)...)
	if err != nil {
		return Affected{All: true, Reason: "go list failed: " + err.Error()}
	}
	pkgs, err = decodeList(out)
	if err != nil {
		return Affected{All: true, Reason: "go list output unreadable: " + err.Error()}
	}
	return affectedBy(root, pkgs, changed, strict)
}

func affectedBy(root string, pkgs []listedPackage, changed []string, strict bool) Affected {
	idx, err := index(root, pkgs)
	if err != nil {
		return Affected{All: true, Reason: err.Error()}
	}
	if idx.symlinked != "" {
		return Affected{All: true, Reason: idx.symlinked + " is compiled or embedded through a symlink, so no change can be mapped to its packages"}
	}
	reached, tested := map[string]bool{}, map[string]bool{}
	for _, f := range changed {
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(f))); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return Affected{All: true, Reason: f + " is a symlink, so no change to it can be mapped to the packages that read it"}
		}
		test, isTest := idx.tests[f]
		owner := idx.owner(f, strict)
		embedders := idx.embeds[f]
		switch {
		case isTest:
			tested[test] = true
		case owner == nil && strict:
			return Affected{All: true, Reason: f + " is no Go file of a package folder, and a test of any package may read it"}
		case owner == nil && len(embedders) == 0:
			return Affected{All: true, Reason: f + " is in no package"}
		}
		for _, p := range embedders {
			reached[p] = true
		}
		if !isTest {
			for _, p := range owner {
				reached[p] = true
			}
		}
	}
	var roots, affected []string
	for _, p := range pkgs {
		if p.Standard || p.DepOnly {
			continue
		}
		r := rootOf(p)
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
		if slices.Contains(affected, r) {
			continue
		}
		if tested[r] || reached[bare(p.ImportPath)] || slices.ContainsFunc(p.Deps, func(d string) bool { return reached[bare(d)] }) {
			affected = append(affected, r)
		}
	}
	slices.Sort(affected)
	others := slices.DeleteFunc(slices.Sorted(slices.Values(roots)), func(r string) bool { return slices.Contains(affected, r) })
	if len(affected) == 0 {
		return Affected{Others: others, Reason: fmt.Sprintf("no package of %d reached", len(roots))}
	}
	return Affected{Packages: affected, Others: others, Reason: fmt.Sprintf("%d of %d packages reached", len(affected), len(roots))}
}

func decodeList(data []byte) ([]listedPackage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var out []listedPackage
	for {
		var p listedPackage
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
}

type packageIndex struct {
	dirs      map[string][]string
	embeds    map[string][]string
	tests     map[string]string
	symlinked string
}

func index(root string, pkgs []listedPackage) (packageIndex, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return packageIndex{}, fmt.Errorf("resolve %s: %w", root, err)
	}
	idx := packageIndex{dirs: map[string][]string{}, embeds: map[string][]string{}, tests: map[string]string{}}
	links := newResolver(filepath.EvalSymlinks)
	for _, p := range pkgs {
		if p.Standard || p.Dir == "" || p.ForTest != "" || strings.Contains(p.ImportPath, " ") || (p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test")) {
			continue
		}
		dir, ok := relative(realRoot, p.Dir)
		if !ok {
			continue
		}
		idx.dirs[dir] = append(idx.dirs[dir], p.ImportPath)
		for _, e := range slices.Concat(p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles) {
			f := path.Join(dir, e)
			idx.embeds[f] = append(idx.embeds[f], p.ImportPath)
		}
		for _, t := range slices.Concat(p.TestGoFiles, p.XTestGoFiles) {
			idx.tests[path.Join(dir, t)] = p.ImportPath
		}
		for _, f := range slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
			p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.TestGoFiles, p.XTestGoFiles, p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles) {
			if idx.symlinked == "" && links.throughLink(root, realRoot, filepath.Join(p.Dir, filepath.FromSlash(f))) {
				idx.symlinked = path.Join(dir, f)
			}
		}
	}
	return idx, nil
}

type resolved struct {
	path string
	err  error
}

type resolver struct {
	eval    func(string) (string, error)
	folders map[string]resolved
}

func newResolver(eval func(string) (string, error)) *resolver {
	return &resolver{eval: eval, folders: map[string]resolved{}}
}

func (r *resolver) real(file string) (string, error) {
	if runtime.GOOS == "windows" {
		return r.eval(file)
	}
	dir := filepath.Dir(file)
	folder, ok := r.folders[dir]
	if !ok {
		folder.path, folder.err = r.eval(dir)
		r.folders[dir] = folder
	}
	if folder.err != nil {
		return r.eval(file)
	}
	fi, err := os.Lstat(file)
	switch {
	case err != nil:
		return "", err
	case fi.Mode()&fs.ModeSymlink != 0:
		return r.eval(file)
	}
	return filepath.Join(folder.path, filepath.Base(file)), nil
}

func (r *resolver) throughLink(root, realRoot, file string) bool {
	lexical, err := filepath.Rel(root, file)
	if err != nil || outside(lexical) {
		lexical, err = filepath.Rel(realRoot, file)
	}
	if err != nil || outside(lexical) {
		return false
	}
	real, err := r.real(file)
	if err != nil {
		_, missing := os.Lstat(file)
		return !errors.Is(missing, fs.ErrNotExist)
	}
	resolved, err := filepath.Rel(realRoot, real)
	return err != nil || resolved != lexical
}

func outside(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func relative(realRoot, dir string) (string, bool) {
	if rel, ok := underRoot(realRoot, dir); ok {
		return rel, true
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	return underRoot(realRoot, real)
}

func underRoot(root, dir string) (string, bool) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func (idx packageIndex) owner(file string, strict bool) []string {
	if !strict {
		return idx.nearest(file)
	}
	if path.Ext(file) != ".go" {
		return nil
	}
	return idx.dirs[path.Dir(file)]
}

func (idx packageIndex) nearest(file string) []string {
	for d := path.Dir(file); ; d = path.Dir(d) {
		if p, ok := idx.dirs[d]; ok {
			return p
		}
		if d == "." || d == "/" {
			return nil
		}
	}
}

func rootOf(p listedPackage) string {
	if p.ForTest != "" {
		return p.ForTest
	}
	if p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test") {
		return strings.TrimSuffix(p.ImportPath, ".test")
	}
	return bare(p.ImportPath)
}

func bare(importPath string) string {
	name, _, _ := strings.Cut(importPath, " ")
	return name
}

// BuildFlags returns the flags of a go test flag string that change which files compile: -tags, -race, -msan, -asan, -mod, -modfile, -overlay.
func BuildFlags(flags string) []string {
	var out []string
	fields := strings.Fields(flags)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		name, _, hasValue := strings.Cut(strings.TrimLeft(f, "-"), "=")
		switch {
		case !strings.HasPrefix(f, "-"):
		case slices.Contains(boolBuildFlags, name):
			out = append(out, f)
		case slices.Contains(valueBuildFlags, name) && hasValue:
			out = append(out, f)
		case slices.Contains(valueBuildFlags, name) && i+1 < len(fields):
			out = append(out, f, fields[i+1])
			i++
		}
	}
	return out
}

var boolBuildFlags = []string{"race", "msan", "asan"}

var valueBuildFlags = []string{"tags", "mod", "modfile", "overlay"}

// CompileFlags returns BuildFlags plus the flags that change the code a test binary is built from: -ldflags, -gcflags, -asmflags, -trimpath.
func CompileFlags(flags string) []string {
	out := BuildFlags(flags)
	for _, f := range parseFlags(flags) {
		switch f.name {
		case "ldflags", "gcflags", "asmflags":
			if f.hasValue {
				out = append(out, "-"+f.name+"="+f.value)
			}
		case "trimpath":
			out = append(out, f.raw())
		}
	}
	return out
}

// BinaryFlags returns the flags of a go test flag string that a test binary reads while it runs, as -test.name:
// -short, -cpu, -count, -parallel, -timeout.
func BinaryFlags(flags string) []string {
	return binaryFlags(parseFlags(flags))
}

func binaryFlags(words []flagWord) []string {
	var out []string
	for _, f := range words {
		switch f.name {
		case "short":
			out = append(out, "-test."+f.raw()[1:])
		case "cpu", "count", "parallel", "timeout":
			if f.hasValue {
				out = append(out, "-test."+f.name+"="+f.value)
			}
		}
	}
	return out
}

type flagWord struct {
	name, value string
	hasValue    bool
}

func (f flagWord) raw() string {
	if f.hasValue {
		return "-" + f.name + "=" + f.value
	}
	return "-" + f.name
}

var valueFlags = []string{
	"tags", "mod", "modfile", "overlay", "ldflags", "gcflags", "asmflags", "count", "cpu", "parallel", "timeout", "shuffle",
	"vet", "covermode", "coverpkg", "benchtime", "blockprofilerate", "memprofilerate", "mutexprofilefraction", "run", "skip",
}

// GOFLAGSBinaryFlags returns the test binary flags of a GOFLAGS value, split by go's quoting rules, as BinaryFlags does.
func GOFLAGSBinaryFlags(goflags string) ([]string, error) {
	fields, err := SplitQuoted(goflags)
	if err != nil {
		return nil, fmt.Errorf("GOFLAGS: %w", err)
	}
	return binaryFlags(parseFields(fields)), nil
}

// SplitQuoted splits s into words the way go splits GOFLAGS: by white space, with single or double quotes around a word.
func SplitQuoted(s string) ([]string, error) {
	var out []string
	for {
		s = strings.TrimLeft(s, " \t\n\r")
		if s == "" {
			return out, nil
		}
		if q := s[0]; q == '"' || q == '\'' {
			end := strings.IndexByte(s[1:], q)
			if end < 0 {
				return nil, fmt.Errorf("unterminated %c string", q)
			}
			out = append(out, s[1:end+1])
			s = s[end+2:]
			continue
		}
		end := strings.IndexAny(s, " \t\n\r")
		if end < 0 {
			end = len(s)
		}
		out = append(out, s[:end])
		s = s[end:]
	}
}

func parseFlags(flags string) []flagWord {
	fields, err := SplitQuoted(flags)
	if err != nil {
		fields = strings.Fields(flags)
	}
	return parseFields(fields)
}

func parseFields(fields []string) []flagWord {
	var out []flagWord
	for i := 0; i < len(fields); i++ {
		body, ok := strings.CutPrefix(fields[i], "--")
		if !ok {
			body, ok = strings.CutPrefix(fields[i], "-")
		}
		if !ok || body == "" {
			continue
		}
		name, value, hasValue := strings.Cut(body, "=")
		name = strings.TrimPrefix(name, "test.")
		if !hasValue && slices.Contains(valueFlags, name) && i+1 < len(fields) {
			i++
			value, hasValue = fields[i], true
		}
		out = append(out, flagWord{name: name, value: value, hasValue: hasValue})
	}
	return out
}

// WithBuildFlags returns a Runner that adds flags to every go list and go test -list it runs through r.
func WithBuildFlags(r Runner, flags []string) Runner {
	if len(flags) == 0 || r == nil {
		return r
	}
	return listing{inner: r, flags: flags}
}

type listing struct {
	inner Runner
	flags []string
}

func (l listing) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	switch {
	case name != "go" || len(args) == 0:
	case args[0] == "list":
		args = slices.Concat(args[:1], l.flags, args[1:])
	case args[0] == "test" && len(args) > 1 && args[1] == "-list":
		args = slices.Concat(args[:1], l.flags, args[1:])
	}
	return l.inner.Run(ctx, dir, name, args...)
}
