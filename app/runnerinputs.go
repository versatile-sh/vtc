package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/core/affect"
	"github.com/versatile-sh/vtc/core/cache"
	"github.com/versatile-sh/vtc/internal/fingerprint"
	"github.com/versatile-sh/vtc/internal/golist"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
)

const inputsSchema = "vtc-inputs 1"

var inputsCommand = command{
	name: "inputs", args: "[task]", example: "vtc inputs unit --hash",
	summary: "Print what a task, or one CI shard of it, reads: its files and the variables that change its result.",
	about: "For a task split or selected by gotest: every file of the in-project packages its tests build (Go files of every\n" +
		"dependency, embeds, testdata, every file beside a package), go.mod, go.sum, the configuration and the files its\n" +
		"inputs select; for any other task, the files its inputs select. --hash prints one digest of all of it, the Go\n" +
		"toolchain and build settings and this binary's version: equal digests mean the task would read the same things.",
	options: []option{
		{[]string{"format"}, "<list|turbo|vtc>", "list: one repo-relative path per line, then $NAME per variable (default);\nturbo: the inputs and env of a turbo.json task; vtc: the go and inputs keys of a task runner step"},
		{[]string{"hash"}, "", "print one sha256 digest of the files, the variables' values and the versions instead"},
		{[]string{"plan"}, "<file>", "a CI shard plan: read the units of --shard from it instead of the task's packages"},
		{[]string{"shard"}, "<i>", "the shard of --plan, from 0"},
		{[]string{"json"}, "", "print the files and variables as JSON; with --hash, the digest too"},
		gateOption,
		cwdOption,
	},
}

var goEnvKeys = []string{
	"CGO_ENABLED", "GO111MODULE", "GO386", "GOAMD64", "GOARCH", "GOARM", "GOARM64", "GODEBUG", "GOEXPERIMENT", "GOFIPS140", "GOFLAGS", "GOMIPS",
	"GOMIPS64", "GOOS", "GOPPC64", "GORISCV64", "GOTOOLCHAIN", "GOWASM", "GOWORK",
}

var processEnvKeys = []string{"CC", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS", "CXX", "PKG_CONFIG"}

var stampFiles = []string{"go.mod", "go.sum", "go.work", "go.work.sum", "modules.txt"}

type inputSet struct {
	files   []cache.File
	globs   []string
	modules []string
	goEnv   map[string]string
	shard   string
	pkgs    []string
	flags   string
	isGo    bool
}

func inputsCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := flagSet(inputsCommand)
	format := fs.String("format", "list", "")
	asHash := fs.Bool("hash", false, "")
	planFile := fs.String("plan", "", "")
	shardText := fs.String("shard", "", "")
	asJSON := fs.Bool("json", false, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(inputsCommand, fs, args)
	if err != nil {
		return err
	}
	task, err := oneOptional(positional, "task")
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"list", "turbo", "vtc"}, *format) {
		return badUsage(fmt.Sprintf("--format %q: use list, turbo or vtc", *format))
	}
	if *asHash && *format != "list" {
		return badUsage("--hash prints one digest and takes no --format")
	}
	if *asJSON && *format != "list" {
		return badUsage("--json prints the list as JSON and takes no --format")
	}
	if (*planFile == "") != (*shardText == "") {
		return badUsage("--plan and --shard go together: the plan file and the shard index in it")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	_, loading := trace.Start(ctx, "config", "load")
	cfg, err := loadConfig(env)
	loading.End()
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, *name)
	if err != nil {
		return err
	}
	var units []string
	var shardDigest string
	if *planFile != "" {
		if task, units, shardDigest, err = readShard(env, *planFile, *shardText, task); err != nil {
			return err
		}
	}
	if task == "" {
		return badUsage("inputs needs a task: vtc inputs <task> (see vtc ls)")
	}
	i := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == task })
	if i < 0 {
		return codedUsage(codeUnknownTarget, fmt.Sprintf("no task %q in gate %s (see vtc ls)", task, g.Name))
	}
	cctx, collecting := trace.Start(ctx, "inputs", "collect")
	set, err := collectInputs(cctx, env, g, g.Steps[i], units)
	collecting.End()
	if err != nil {
		return err
	}
	set.shard = shardDigest
	if *asHash {
		dctx, digesting := trace.Start(ctx, "inputs", "digest")
		digest, err := set.digest(dctx, env, g, g.Steps[i])
		digesting.End()
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(stdout, newInputsDoc(task, set, digest))
		}
		fmt.Fprintln(stdout, digest)
		return nil
	}
	if *asJSON {
		return printJSON(stdout, newInputsDoc(task, set, ""))
	}
	switch *format {
	case "turbo":
		return set.writeTurbo(stdout)
	case "vtc":
		set.writeStep(stdout)
	default:
		set.writeList(stdout)
	}
	return nil
}

type planShard struct {
	Task   string `json:"task"`
	Dir    string `json:"dir"`
	Shards []struct {
		Index int      `json:"index"`
		Units []string `json:"units"`
	} `json:"shards"`
}

func readShard(env Env, file, index, task string) (string, []string, string, error) {
	n, err := strconv.Atoi(index)
	if err != nil || n < 0 {
		return "", nil, "", badUsage(fmt.Sprintf("--shard %q: give the shard index, from 0", index))
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(env.Dir, file)
	}
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return "", nil, "", fmt.Errorf("read the plan: %w", err)
	}
	var p planShard
	if err := json.Unmarshal(data, &p); err != nil {
		return "", nil, "", fmt.Errorf("read the plan %s: %w", file, err)
	}
	if task != "" && task != p.Task {
		return "", nil, "", badUsage(fmt.Sprintf("the plan is for task %q, not %q", p.Task, task))
	}
	for _, s := range p.Shards {
		if s.Index != n {
			continue
		}
		units := slices.Sorted(slices.Values(s.Units))
		id, err := json.Marshal(struct {
			Task  string   `json:"task"`
			Dir   string   `json:"dir"`
			Index int      `json:"index"`
			Units []string `json:"units"`
		}{p.Task, p.Dir, n, units})
		if err != nil {
			return "", nil, "", err
		}
		var pkgs []string
		for _, u := range units {
			if pkg := golist.Bare(u); !slices.Contains(pkgs, pkg) {
				pkgs = append(pkgs, pkg)
			}
		}
		return p.Task, pkgs, "sha256-" + cache.Digest(id), nil
	}
	return "", nil, "", badUsage(fmt.Sprintf("the plan has %d shards and no shard %d", len(p.Shards), n))
}

func collectInputs(ctx context.Context, env Env, g port.Gate, step port.Step, units []string) (inputSet, error) {
	var set inputSet
	tree := fingerprint.Tree{Root: env.Dir}
	globs := slices.Concat(affect.DefaultAlways, g.Always, step.Inputs)
	listed, err := tree.Files(globs)
	if err != nil {
		return set, err
	}
	set.globs = slices.Concat(literal(listed), step.Inputs)
	if !usesGotest(step) {
		if len(step.Inputs) == 0 {
			return set, badUsage(fmt.Sprintf("task %s has no inputs and is not split or selected by gotest, so what it reads is unknown (fix: give it inputs)", step.ID))
		}
		set.files = listed
		return set, nil
	}
	set.isGo = true
	patterns, flags := gotestOptions(step)
	if len(units) > 0 {
		patterns = units
	}
	set.pkgs, set.flags = patterns, flags
	runner := (&keyer{env: env}).runner(step.Env)
	var stampWalk string
	var stampErr error
	var wg sync.WaitGroup
	wg.Go(func() { stampWalk, stampErr = treeStamp(env.Dir) })
	set.goEnv, err = buildEnv(ctx, env, step, runner)
	wg.Wait()
	if err != nil {
		return set, err
	}
	if err := plainBuild(flags, set.goEnv["GOFLAGS"]); err != nil {
		return set, err
	}
	stamp := ""
	if stampErr == nil {
		stamp = cache.Digest([]byte(stampWalk + "\n" + envLines(set.goEnv)))
	}
	pkgs, err := closurePackages(ctx, env, step, runner, patterns, flags, stamp)
	if err != nil {
		return set, err
	}
	var dirs []string
	for _, p := range pkgs {
		if p.Standard || p.TestMain || p.Dir == "" || versionedModule(p.Module) {
			continue
		}
		if rel := relTo(env.Dir, p.Dir); !slices.Contains(dirs, rel) {
			dirs = append(dirs, rel)
		}
	}
	var goFiles []cache.File
	var modules, names, owned []string
	var goErr, ownErr error
	wg.Go(func() { goFiles, modules, goErr = tree.Go(step.Dir, pkgs) })
	names, owned, ownErr = ownedNames(ctx, env, dirs)
	wg.Wait()
	if err := errors.Join(goErr, ownErr); err != nil {
		return set, err
	}
	known := map[string]bool{}
	for _, f := range slices.Concat(listed, goFiles) {
		known[f.Path] = true
	}
	beside, err := digestAll(env.Dir, slices.DeleteFunc(names, func(n string) bool { return known[n] }))
	if err != nil {
		return set, err
	}
	set.files = mergeFiles(listed, goFiles, beside)
	for _, f := range set.files {
		if path.IsAbs(f.Path) || filepath.IsAbs(f.Path) || strings.HasPrefix(f.Path, "../") {
			return set, badUsage(fmt.Sprintf("%s is outside the project, so it cannot be named relative to it (fix: run from the root that holds it)", f.Path))
		}
	}
	set.modules = modules
	set.globs = coverGlobs(owned, set.files, set.globs)
	return set, nil
}

func plainBuild(flags, goflags string) error {
	for _, f := range gotest.BuildFlags(flags + " " + goflags) {
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		if name == "overlay" || name == "modfile" {
			return badUsage(fmt.Sprintf("-%s replaces files by a file vtc does not read, so what the step reads cannot be listed (fix: drop -%s from the flags and GOFLAGS of this step)", name, name))
		}
	}
	return nil
}

func buildEnv(ctx context.Context, env Env, step port.Step, runner gotest.Runner) (map[string]string, error) {
	keys := append([]string{"GOVERSION", "GOENV"}, goEnvKeys...)
	values, err := golist.Env(ctx, runner, filepath.Join(env.Dir, step.Dir), keys...)
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	out := map[string]string{}
	for i, k := range keys {
		out[k] = values[i]
	}
	if w := out["GOWORK"]; filepath.IsAbs(w) {
		out["GOWORK"] = relTo(env.Dir, w)
	}
	out["GOENV"] = "missing"
	if data, err := os.ReadFile(filepath.Clean(values[1])); err == nil {
		out["GOENV"] = cache.Digest(data)
	}
	for _, k := range processEnvKeys {
		v, set := lookupEnv(env.Environ, k)
		if s, ok := step.Env[k]; ok {
			v, set = s, true
		}
		if set {
			out[k] = v
		}
	}
	return out, nil
}

func lookupEnv(environ []string, key string) (string, bool) {
	for i := len(environ) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(environ[i], key+"="); ok {
			return v, true
		}
	}
	return "", false
}

func envLines(values map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(values)) {
		fmt.Fprintf(&b, "%s=%q\n", k, values[k])
	}
	return b.String()
}

func versionedModule(m *gotest.Module) bool {
	switch {
	case m == nil || m.Main:
		return false
	case m.Replace != nil:
		return m.Replace.Version != ""
	}
	return m.Version != ""
}

var skippedDirs = []string{".git", stateDir, legacyStateDir, ".turbo", "node_modules", "vendor"}

func ownedNames(ctx context.Context, env Env, dirs []string) ([]string, []string, error) {
	var names, owned []string
	var walk func(rel string, whole bool) error
	walk = func(rel string, whole bool) error {
		entries, err := os.ReadDir(filepath.Join(env.Dir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("%w: %w", fingerprint.ErrUnhashable, err)
		}
		if !whole {
			owned = append(owned, path.Join(rel, "*"))
		}
		for _, e := range entries {
			child := path.Join(rel, e.Name())
			abs := filepath.Join(env.Dir, filepath.FromSlash(child))
			switch {
			case !e.IsDir() && !(e.Type()&iofs.ModeSymlink != 0 && isDir(abs)):
				names = append(names, child)
			case !e.IsDir() || slices.Contains(skippedDirs, e.Name()) || slices.Contains(dirs, child):
			case whole || e.Name() == "testdata" || strings.HasPrefix(e.Name(), "_") || strings.HasPrefix(e.Name(), "."):
				if !whole {
					owned = append(owned, path.Join(child, "**"))
				}
				if err := walk(child, true); err != nil {
					return err
				}
			case !holdsPackage(abs):
				if err := walk(child, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, d := range dirs {
		if d == ".." || strings.HasPrefix(d, "../") || path.IsAbs(d) || filepath.IsAbs(d) {
			return nil, nil, badUsage(fmt.Sprintf("package folder %s is outside the project, so it cannot be named relative to it", d))
		}
		if err := walk(d, false); err != nil {
			return nil, nil, err
		}
	}
	if ig, ok := env.Registry.Repo.(interface {
		Ignored(ctx context.Context, dir string, paths []string) ([]string, error)
	}); ok && len(names) > 0 {
		if ignored, err := ig.Ignored(ctx, env.Dir, names); err == nil {
			names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(ignored, n) })
		}
	}
	return names, owned, nil
}

func digestAll(root string, names []string) ([]cache.File, error) {
	files := make([]cache.File, len(names))
	errs := make([]error, len(names))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(len(names), runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for i := range next {
				d, err := fileDigest(filepath.Join(root, filepath.FromSlash(names[i])))
				files[i], errs[i] = cache.File{Path: names[i], Digest: d}, err
			}
		})
	}
	for i := range names {
		next <- i
	}
	close(next)
	wg.Wait()
	return files, errors.Join(errs...)
}

func holdsPackage(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(entries, func(e iofs.DirEntry) bool {
		return !e.IsDir() && (strings.HasSuffix(e.Name(), ".go") || e.Name() == "go.mod")
	})
}

func fileDigest(p string) (string, error) {
	f, err := os.Open(filepath.Clean(p))
	if err != nil {
		return "", fmt.Errorf("%w: %w", fingerprint.ErrUnhashable, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("%w: read %s: %w", fingerprint.ErrUnhashable, p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func relTo(root, p string) string {
	for _, r := range []string{root, evalOr(root)} {
		for _, q := range []string{p, evalOr(p)} {
			if rel, err := filepath.Rel(r, q); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(p)
}

func evalOr(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func mergeFiles(sets ...[]cache.File) []cache.File {
	byPath := map[string]cache.File{}
	for _, set := range sets {
		for _, f := range set {
			byPath[f.Path] = f
		}
	}
	out := slices.Collect(maps.Values(byPath))
	slices.SortFunc(out, func(a, b cache.File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func literal(files []cache.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

func coverGlobs(owned []string, files []cache.File, extra []string) []string {
	out := slices.Concat(extra, owned)
	for _, f := range files {
		if !slices.ContainsFunc(owned, func(g string) bool { return covers(g, f.Path) }) {
			out = append(out, f.Path)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func covers(glob, file string) bool {
	if root, ok := strings.CutSuffix(glob, "/**"); ok {
		return root == "." || strings.HasPrefix(file, root+"/")
	}
	return path.Dir(file) == path.Dir(glob)
}

type closureMemo struct {
	Stamp    string           `json:"stamp"`
	Packages []gotest.Package `json:"packages"`
}

func closurePackages(ctx context.Context, env Env, step port.Step, runner gotest.Runner, patterns []string, flags, stamp string) ([]gotest.Package, error) {
	request := sha256.New()
	fmt.Fprintf(request, "%s\n%s\n%s\n%q\n%q\n", Version, env.Dir, step.Dir, flags, patterns)
	for _, k := range slices.Sorted(maps.Keys(step.Env)) {
		fmt.Fprintf(request, "env %q %q\n", k, step.Env[k])
	}
	memoPath := filepath.Join(env.cache(), "vtc", "inputs", hex.EncodeToString(request.Sum(nil))+".json")
	if stamp != "" {
		if data, err := os.ReadFile(filepath.Clean(memoPath)); err == nil {
			var m closureMemo
			if json.Unmarshal(data, &m) == nil && m.Stamp == stamp {
				return m.Packages, nil
			}
		}
	}
	g, err := gotest.New(gotest.WithBuildFlags(runner, gotest.BuildFlags(flags)))
	if err != nil {
		return nil, err
	}
	c, err := g.Closure(ctx, filepath.Join(env.Dir, step.Dir), patterns)
	if err != nil {
		return nil, err
	}
	var pkgs []gotest.Package
	for _, p := range c.For(nil) {
		if !p.Standard {
			p.Deps = nil
			pkgs = append(pkgs, p)
		}
	}
	if stamp != "" {
		writeMemo(memoPath, closureMemo{Stamp: stamp, Packages: pkgs})
	}
	return pkgs, nil
}

func writeMemo(file string, m closureMemo) {
	data, err := json.Marshal(m)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(file), 0o750) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".memo-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), file) != nil {
		_ = os.Remove(tmp.Name())
	}
}

func treeStamp(root string) (string, error) {
	sum := sha256.New()
	err := filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".turbo" || rel == stateDir || rel == legacyStateDir || strings.HasPrefix(rel, legacyStateDir+"-copy-") {
				return filepath.SkipDir
			}
			fmt.Fprintf(sum, "dir %q\n", rel)
			return nil
		}
		fmt.Fprintf(sum, "file %q %d\n", rel, d.Type())
		if strings.HasSuffix(d.Name(), ".go") || slices.Contains(stampFiles, d.Name()) {
			return hashFile(sum, p)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func hashFile(sum hash.Hash, p string) error {
	f, err := os.Open(filepath.Clean(p))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	fmt.Fprintf(sum, "content %x\n", h.Sum(nil))
	return nil
}

func (s inputSet) digest(ctx context.Context, env Env, g port.Gate, step port.Step) (string, error) {
	sum := sha256.New()
	fmt.Fprintf(sum, "%s\ntool vtc %s\n", inputsSchema, Version)
	for _, k := range slices.Sorted(maps.Keys(s.goEnv)) {
		fmt.Fprintf(sum, "go %s=%q\n", k, s.goEnv[k])
	}
	if s.shard != "" {
		fmt.Fprintf(sum, "shard %s\n", s.shard)
	}
	k := &keyer{env: env, tools: map[string]cache.Tool{}}
	for _, t := range g.Tools {
		tool, err := k.tool(ctx, step, t)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "tool %q %s\n", tool.Command, tool.Digest)
	}
	for _, m := range s.modules {
		fmt.Fprintf(sum, "module %q\n", m)
	}
	for _, f := range s.files {
		fmt.Fprintf(sum, "file %q %s\n", f.Path, f.Digest)
	}
	return "sha256-" + hex.EncodeToString(sum.Sum(nil)), nil
}

func (s inputSet) envNames() []string {
	if !s.isGo {
		return nil
	}
	return slices.Sorted(slices.Values(slices.Concat(goEnvKeys, processEnvKeys, []string{"GOENV"})))
}

func (s inputSet) writeList(w io.Writer) {
	for _, f := range s.files {
		fmt.Fprintln(w, f.Path)
	}
	for _, k := range s.envNames() {
		fmt.Fprintf(w, "$%s\n", k)
	}
}

func (s inputSet) writeTurbo(w io.Writer) error {
	inputs := make([]string, len(s.globs))
	for i, g := range s.globs {
		inputs[i] = "$TURBO_ROOT$/" + strings.TrimPrefix(g, "./")
	}
	env := s.envNames()
	if env == nil {
		env = []string{}
	}
	data, err := json.MarshalIndent(struct {
		Inputs []string `json:"inputs"`
		Env    []string `json:"env"`
	}{inputs, env}, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func (s inputSet) writeStep(w io.Writer) {
	if s.isGo {
		fmt.Fprintln(w, "go:")
		fmt.Fprintln(w, "  packages:")
		for _, p := range s.pkgs {
			fmt.Fprintf(w, "    - %s\n", strconv.Quote(p))
		}
		if s.flags != "" {
			fmt.Fprintf(w, "  flags: %s\n", strconv.Quote(s.flags))
		}
	}
	fmt.Fprintln(w, "inputs:")
	for _, g := range s.globs {
		fmt.Fprintf(w, "  - %s\n", strconv.Quote(g))
	}
	if s.shard != "" {
		fmt.Fprintln(w, "env:")
		fmt.Fprintf(w, "  VTC_SHARD: %s\n", strconv.Quote(s.shard))
	}
}
