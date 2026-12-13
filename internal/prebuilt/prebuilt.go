// Package prebuilt builds and vets the test binaries of a CI plan once, then runs them on each shard as go test -json
// would; a package whose binary is missing or changed runs through go test itself.
package prebuilt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
)

// Schema is the version of the manifest format.
const Schema = 2

// ManifestFile is the name of the manifest inside a build directory.
const ManifestFile = "manifest.json"

// Manifest binds the binaries of one build to the plan, the go test flags, the go env values and the module root they
// were built for.
type Manifest struct {
	Schema       int                `json:"schema"`
	Plan         string             `json:"plan"`
	Flags        string             `json:"flags"`
	Packages     map[string]Package `json:"packages"`
	GOROOT       string             `json:"goroot"`
	Version      string             `json:"go_version"`
	Env          map[string]string  `json:"env"`
	Root         string             `json:"root"`
	Test2JSON    string             `json:"test2json,omitempty"`
	Test2JSONSum string             `json:"test2json_sha256,omitempty"`
}

var buildEnv = []string{"GOVERSION", "GOOS", "GOARCH", "GOEXPERIMENT", "GOFLAGS", "GOFIPS140", "CGO_ENABLED", "CGO_CFLAGS",
	"CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS", "CC", "CXX", "GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS",
	"GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM"}

func goEnv(ctx context.Context, dir string, environ []string, names ...string) (map[string]string, error) {
	out, err := trace.Output(ctx, goCommand(ctx, dir, environ, slices.Concat([]string{"env", "-json"}, names)...))
	if err != nil {
		return nil, err
	}
	vars := map[string]string{}
	if err := json.Unmarshal(out, &vars); err != nil {
		return nil, err
	}
	return vars, nil
}

func builtFor(ctx context.Context, dir string, environ []string, m Manifest) bool {
	vars, err := goEnv(ctx, dir, environ, buildEnv...)
	if err != nil || len(m.Env) != len(buildEnv) {
		return false
	}
	for _, k := range buildEnv {
		if want, ok := m.Env[k]; !ok || vars[k] != want {
			return false
		}
	}
	return true
}

// Package is how a shard runs one package without go test: its binary and digest, or no test files.
type Package struct {
	Dir     string `json:"dir"`
	Binary  string `json:"binary,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	NoTests bool   `json:"no_tests,omitempty"`
}

// BuildRequest is one build: the module directory, the environment, the go test flags of the step, its packages, the
// plan ID and the build directory, which is emptied first.
type BuildRequest struct {
	Dir      string
	Environ  []string
	Flags    string
	Packages []string
	Plan     string
	Out      string
}

// Built counts the packages of a build: with a binary, without test files, and left to go test.
type Built struct {
	Binaries int
	NoTests  int
	Left     int
	Note     string
}

// ErrFlags reports go test flags whose binaries cannot be run the way go test runs them.
var ErrFlags = errors.New("the go test flags need go test itself (only -count=1 runs with build and test flags go test passes on)")

// ErrVersion reports a toolchain other than the one whose go test -json output the runner is proven to reproduce.
var ErrVersion = errors.New("the test binaries run as go1.27's go test runs them, and the toolchain is another version")

const converterVersion = "go1.27"

var buildBool = []string{"race", "msan", "asan", "trimpath", "modcacherw", "buildvcs"}

var buildValue = []string{"tags", "vet", "mod", "modfile", "overlay", "ldflags", "gcflags", "asmflags", "p"}

var listValue = []string{"tags", "mod", "modfile", "overlay"}

var testBool = []string{"short", "fullpath", "benchmem"}

var testValue = []string{"count", "parallel", "shuffle", "cpu", "timeout", "run", "skip", "benchtime", "blockprofilerate",
	"memprofilerate", "mutexprofilefraction"}

type plan struct {
	build, list, test []string
	packages          []string
	jobs              int
	timeout           time.Duration
	timeoutSet        bool
	json              bool
}

func parse(words []string) (plan, bool) {
	p := plan{jobs: runtime.GOMAXPROCS(0), timeout: 10 * time.Minute}
	countOne := false
	for i := 0; i < len(words); i++ {
		f := words[i]
		if !strings.HasPrefix(f, "-") {
			p.packages = words[i:]
			break
		}
		if strings.HasPrefix(f, "-test.") {
			return plan{}, false
		}
		name, value, has := strings.Cut(strings.TrimLeft(f, "-"), "=")
		valued := slices.Contains(buildValue, name) || slices.Contains(testValue, name)
		if valued && !has {
			if i+1 >= len(words) {
				return plan{}, false
			}
			i++
			value, has = words[i], true
		}
		word := "-" + name
		if has {
			word += "=" + value
		}
		switch {
		case name == "json" && !has:
			p.json = true
		case slices.Contains(buildBool, name):
			p.build = append(p.build, word)
		case name == "p":
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 {
				return plan{}, false
			}
			p.jobs = n
			p.build = append(p.build, word)
		case slices.Contains(buildValue, name):
			p.build = append(p.build, word)
			if slices.Contains(listValue, name) {
				p.list = append(p.list, word)
			}
		case name == "timeout":
			d, err := time.ParseDuration(value)
			if err != nil {
				return plan{}, false
			}
			p.timeout, p.timeoutSet = d, true
			p.test = append(p.test, "-test.timeout="+d.String())
		case name == "count":
			countOne = value == "1"
			p.test = append(p.test, "-test."+word[1:])
		case slices.Contains(testBool, name) && !has:
			p.test = append(p.test, "-test."+name+"=true")
		case slices.Contains(testBool, name), slices.Contains(testValue, name):
			p.test = append(p.test, "-test."+word[1:])
		default:
			return plan{}, false
		}
	}
	if slices.ContainsFunc(p.packages, func(a string) bool { return strings.HasPrefix(a, "-") }) {
		return plan{}, false
	}
	return p, countOne
}

// Build compiles and vets the test binaries of every package with one go test -c per group of distinct binary names
// and writes the manifest; a group that fails leaves its packages to go test, so the shard prints go test's own failure.
func Build(ctx context.Context, r BuildRequest) (Built, error) {
	if err := os.RemoveAll(r.Out); err != nil {
		return Built{}, err
	}
	p, ok := parse(strings.Fields(r.Flags))
	if !ok || len(p.packages) > 0 {
		return Built{}, ErrFlags
	}
	if err := os.MkdirAll(r.Out, 0o750); err != nil {
		return Built{}, err
	}
	pkgs, err := list(ctx, r.Dir, r.Environ, p, r.Packages)
	if err != nil {
		return Built{}, err
	}
	vars, err := goEnv(ctx, r.Dir, r.Environ, append([]string{"GOROOT"}, buildEnv...)...)
	if err != nil {
		return Built{}, err
	}
	root, version := vars["GOROOT"], vars["GOVERSION"]
	if version != converterVersion && !strings.HasPrefix(version, converterVersion+".") {
		return Built{}, ErrVersion
	}
	delete(vars, "GOROOT")
	dir, err := filepath.Abs(r.Dir)
	if err != nil {
		return Built{}, err
	}
	m := Manifest{Schema: Schema, Plan: r.Plan, Flags: r.Flags, Packages: map[string]Package{}, GOROOT: root, Version: version, Env: vars, Root: dir}
	built := Built{}
	debug.FreeOSMemory()
	for g, group := range groups(pkgs) {
		out := filepath.Join(r.Out, "g"+strconv.Itoa(g))
		var paths []string
		for _, pk := range group {
			paths = append(paths, pk.path)
		}
		c := goCommand(ctx, r.Dir, r.Environ, slices.Concat([]string{"test", "-c", "-o", out + string(filepath.Separator)}, buildFlags(r.Environ, p), paths)...)
		c.Stdout, c.Stderr = io.Discard, io.Discard
		if trace.Run(ctx, c) != nil {
			continue
		}
		for _, pk := range group {
			rel, err := filepath.Rel(r.Dir, pk.dir)
			if err != nil {
				continue
			}
			entry := Package{Dir: filepath.ToSlash(rel), NoTests: !pk.tests}
			if pk.tests {
				bin := filepath.Join(out, execName(pk.path)+testSuffix())
				sum, err := digest(bin)
				if err != nil {
					continue
				}
				binRel, _ := filepath.Rel(r.Out, bin)
				entry.Binary, entry.SHA256 = filepath.ToSlash(binRel), sum
			}
			m.Packages[pk.path] = entry
		}
	}
	for _, name := range r.Packages {
		e, ok := m.Packages[name]
		switch {
		case !ok:
			built.Left++
		case e.NoTests:
			built.NoTests++
		default:
			built.Binaries++
		}
	}
	var keepErr error
	m.Test2JSON, m.Test2JSONSum, keepErr = keepTest2JSON(ctx, r)
	if keepErr != nil {
		built.Note = "test2json not kept, a cold shard compiles it: " + keepErr.Error()
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Built{}, err
	}
	return built, os.WriteFile(filepath.Join(r.Out, ManifestFile), append(data, '\n'), 0o600)
}

func keepTest2JSON(ctx context.Context, r BuildRequest) (string, string, error) {
	tool, err := testJSON(ctx, r.Dir, r.Environ)
	if err != nil {
		return "", "", err
	}
	src, err := os.Open(filepath.Clean(tool))
	if err != nil {
		return "", "", err
	}
	defer func() { _ = src.Close() }()
	name := filepath.Base(tool)
	kept := filepath.Join(r.Out, name)
	dst, err := os.OpenFile(filepath.Clean(kept), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), src); err != nil {
		_ = dst.Close()
		return "", "", err
	}
	if err := dst.Close(); err != nil {
		return "", "", err
	}
	if err := executable(kept); err != nil {
		return "", "", err
	}
	return name, hex.EncodeToString(h.Sum(nil)), nil
}

func test2JSONTool(ctx context.Context, r RunRequest, m Manifest) (string, error) {
	if m.Test2JSON != "" && m.Test2JSONSum != "" {
		bin := filepath.Join(r.Build, filepath.FromSlash(m.Test2JSON))
		if sum, err := digest(bin); err == nil && sum == m.Test2JSONSum && executable(bin) == nil {
			return bin, nil
		}
	}
	return testJSON(ctx, r.Dir, r.Environ)
}

// Load reads the manifest of a build directory or file.
func Load(name string) (Manifest, error) {
	if fi, err := os.Stat(name); err == nil && fi.IsDir() {
		name = filepath.Join(name, ManifestFile)
	}
	data, err := os.ReadFile(filepath.Clean(name))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", name, err)
	}
	if m.Schema != Schema {
		return Manifest{}, fmt.Errorf("%s: schema %d, want %d", name, m.Schema, Schema)
	}
	return m, nil
}

type pkg struct {
	path, dir string
	tests     bool
}

func list(ctx context.Context, dir string, environ []string, p plan, patterns []string) ([]pkg, error) {
	const format = `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{if or .TestGoFiles .XTestGoFiles}}t{{end}}{{"\t"}}{{if or .Error .DepsErrors}}e{{end}}`
	c := goCommand(ctx, dir, environ, slices.Concat([]string{"list", "-e", "-f", format}, p.list, patterns)...)
	out, err := trace.Output(ctx, c)
	if err != nil {
		return nil, err
	}
	var pkgs []pkg
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimRight(line, "\n"), "\t")
		if len(f) != 4 || f[3] != "" {
			continue
		}
		pkgs = append(pkgs, pkg{path: f[0], dir: f[1], tests: f[2] == "t"})
	}
	return pkgs, nil
}

func groups(pkgs []pkg) [][]pkg {
	var out [][]pkg
	for _, pk := range pkgs {
		base := execName(pk.path)
		i := slices.IndexFunc(out, func(g []pkg) bool {
			return !pk.tests || !slices.ContainsFunc(g, func(o pkg) bool { return o.tests && execName(o.path) == base })
		})
		if i < 0 {
			out = append(out, nil)
			i = len(out) - 1
		}
		out[i] = append(out[i], pk)
	}
	return out
}

func execName(importPath string) string {
	dir, elem := path.Split(importPath)
	if dir != "" && majorVersion(elem) {
		_, elem = path.Split(strings.TrimSuffix(dir, "/"))
	}
	return elem
}

func majorVersion(s string) bool {
	if len(s) < 2 || s[0] != 'v' || s[1] == '0' || s == "v1" {
		return false
	}
	return strings.Trim(s[1:], "0123456789") == ""
}

func testSuffix() string {
	if runtime.GOOS == "windows" {
		return ".test.exe"
	}
	return ".test"
}

func digest(name string) (string, error) {
	f, err := os.Open(filepath.Clean(name))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func executable(name string) error {
	fi, err := os.Stat(name)
	if err != nil || runtime.GOOS == "windows" || fi.Mode()&0o100 != 0 {
		return err
	}
	return os.Chmod(name, fi.Mode()|0o700)
}

func goflags(environ []string) string {
	v := ""
	for _, kv := range environ {
		if s, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			v = s
		}
	}
	return v
}

func buildFlags(environ []string, p plan) []string {
	if strings.Contains(goflags(environ), "ldflags") {
		return p.build
	}
	out := make([]string, 0, len(p.build)+1)
	stripped := false
	for _, w := range p.build {
		if v, ok := strings.CutPrefix(w, "-ldflags="); ok {
			w, stripped = "-ldflags=-s -w "+v, true
		}
		out = append(out, w)
	}
	if !stripped {
		out = append(out, "-ldflags=-s -w")
	}
	return out
}

func goCommand(ctx context.Context, dir string, environ []string, args ...string) *exec.Cmd {
	return within(exec.CommandContext(ctx, "go", args...), dir, environ)
}

func within(c *exec.Cmd, dir string, environ []string) *exec.Cmd {
	c.Dir = dir
	c.Env = slices.Clone(environ)
	if abs, err := filepath.Abs(dir); err == nil {
		c.Env = append(slices.DeleteFunc(c.Env, func(kv string) bool { return strings.HasPrefix(kv, "PWD=") }), "PWD="+abs)
	}
	return c
}

// RunRequest is one go test invocation of a shard: the directory it runs in, the build directory, the words after
// go test, the process environment, the clock and where the output goes.
type RunRequest struct {
	Dir     string
	Build   string
	Args    []string
	Environ []string
	Now     func() time.Time
	Stdout  io.Writer
	Stderr  io.Writer
}

// Run runs the request and returns go test's exit code: each package from its built binary, its output through go's
// test2json tool, when the manifest matches its digest, module root and go env; otherwise through go test.
func Run(ctx context.Context, r RunRequest) int {
	p, ok := parse(r.Args)
	if !ok || !p.json || len(p.packages) == 0 || r.Now == nil {
		return goTest(ctx, r, r.Args, r.Stdout, r.Stderr)
	}
	m, err := Load(r.Build)
	if err != nil {
		return goTest(ctx, r, r.Args, r.Stdout, r.Stderr)
	}
	environ, ok := testEnviron(r.Environ, m)
	if !ok || !sameRoot(r.Dir, m) || !builtFor(ctx, r.Dir, r.Environ, m) {
		return goTest(ctx, r, r.Args, r.Stdout, r.Stderr)
	}
	tool, err := test2JSONTool(ctx, r, m)
	if err != nil {
		return goTest(ctx, r, r.Args, r.Stdout, r.Stderr)
	}
	flags := r.Args[:len(r.Args)-len(p.packages)]
	results := make([]*result, len(p.packages))
	slots := make(chan struct{}, p.jobs)
	var wg sync.WaitGroup
	for i, path := range p.packages {
		res := &result{done: make(chan struct{})}
		results[i] = res
		wg.Go(func() {
			defer close(res.done)
			e, ok := m.Packages[path]
			if ok && e.NoTests {
				noTests(&res.out, path, r.Now)
				return
			}
			bin := ""
			if ok && e.Binary != "" {
				bin = filepath.Join(r.Build, filepath.FromSlash(e.Binary))
				if sum, err := digest(bin); err != nil || sum != e.SHA256 || executable(bin) != nil {
					bin = ""
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			if bin == "" {
				res.code = goTest(ctx, r, slices.Concat(flags, []string{path}), &res.out, &res.err)
				return
			}
			code, ran := runOne(ctx, p, run{environ: environ, now: r.Now, tool: tool}, path, filepath.Join(r.Dir, filepath.FromSlash(e.Dir)), bin, &res.out)
			if !ran {
				code = goTest(ctx, r, slices.Concat(flags, []string{path}), &res.out, &res.err)
			}
			res.code = code
		})
	}
	code := 0
	for _, res := range results {
		<-res.done
		_, _ = r.Stdout.Write(res.out.Bytes())
		_, _ = r.Stderr.Write(res.err.Bytes())
		code = max(code, res.code)
	}
	wg.Wait()
	return code
}

type result struct {
	out  bytes.Buffer
	err  bytes.Buffer
	code int
	done chan struct{}
}

func goTest(ctx context.Context, r RunRequest, args []string, stdout, stderr io.Writer) int {
	c := goCommand(ctx, r.Dir, r.Environ, slices.Concat([]string{"test"}, args)...)
	c.Stdout, c.Stderr = stdout, stderr
	return exitOf(trace.Run(ctx, c))
}

func exitOf(err error) int {
	var e *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &e) && e.ExitCode() > 0:
		return e.ExitCode()
	}
	return 1
}

func testEnviron(environ []string, m Manifest) ([]string, bool) {
	for _, w := range strings.Fields(goflags(environ)) {
		name, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "=")
		name = strings.TrimPrefix(name, "test.")
		if name == "json" || name == "v" || slices.Contains(testBool, name) || slices.Contains(testValue, name) {
			return nil, false
		}
	}
	if m.GOROOT == "" {
		return nil, false
	}
	bin := filepath.Join(m.GOROOT, "bin")
	if fi, err := os.Stat(bin); err != nil || !fi.IsDir() {
		return nil, false
	}
	path := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	if path != "" {
		bin += string(os.PathListSeparator) + path
	}
	return append(slices.Clip(environ), "PATH="+bin), true
}

var noTestsToRun = []byte("\ntesting: warning: no tests to run\n")

type event struct {
	Time    time.Time `json:"Time"`
	Action  string    `json:"Action"`
	Package string    `json:"Package"`
	Test    string    `json:"Test,omitempty"`
	Output  string    `json:"Output,omitempty"`
	Elapsed *float64  `json:"Elapsed,omitempty"`
}

func noTests(w io.Writer, path string, now func() time.Time) {
	at, zero := now(), 0.0
	enc := json.NewEncoder(w)
	_ = enc.Encode(event{Time: at, Action: "start", Package: path})
	_ = enc.Encode(event{Time: at, Action: "output", Package: path, Output: "?   \t" + path + "\t[no test files]\n"})
	_ = enc.Encode(event{Time: at, Action: "skip", Package: path, Elapsed: &zero})
}

func sameRoot(dir string, m Manifest) bool {
	abs, err := filepath.Abs(dir)
	return err == nil && m.Root != "" && abs == m.Root
}

func testJSON(ctx context.Context, dir string, environ []string) (string, error) {
	out, err := trace.Output(ctx, goCommand(ctx, dir, environ, "tool", "-n", "test2json"))
	if err != nil {
		return "", err
	}
	tool := strings.TrimSpace(string(out))
	if _, err := os.Stat(tool); err != nil {
		return "", err
	}
	return tool, nil
}

type run struct {
	environ []string
	now     func() time.Time
	tool    string
}

type converter struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   bytes.Buffer
	path  string
	now   func() time.Time
	start time.Time
	mark  trace.Mark
}

func convert(ctx context.Context, tool, dir, path string, environ []string, now func() time.Time) (*converter, error) {
	c := &converter{path: path, now: now, start: now()}
	c.cmd = within(exec.CommandContext(ctx, tool, "-t", "-p", path), dir, environ)
	c.cmd.Stdout = &c.out
	in, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	c.in = in
	c.mark = trace.Begin(ctx)
	if err := c.cmd.Start(); err != nil {
		c.mark.Done(c.cmd, err)
		return nil, err
	}
	return c, nil
}

func (c *converter) Write(b []byte) (int, error) {
	return c.in.Write(b)
}

func (c *converter) finish(w io.Writer, exited error) error {
	_ = c.in.Close()
	err := c.cmd.Wait()
	c.mark.Done(c.cmd, err)
	ended := false
	for line := range strings.Lines(c.out.String()) {
		var ev event
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip") {
			ended = true
		}
	}
	if !ended {
		action := "pass"
		if exited != nil {
			action = "fail"
		}
		dt := c.now().Sub(c.start).Round(time.Millisecond).Seconds()
		_ = json.NewEncoder(&c.out).Encode(event{Time: c.now(), Action: action, Package: c.path, Elapsed: &dt})
	}
	_, _ = w.Write(c.out.Bytes())
	return err
}

func (p plan) binArgs() []string {
	args := []string{"-test.paniconexit0", "-test.v=test2json"}
	if !p.timeoutSet && p.timeout > 0 {
		args = append(args, "-test.timeout="+p.timeout.String())
	}
	return append(args, p.test...)
}

func (p plan) deadlines() (kill, wait time.Duration) {
	if p.timeout <= 0 {
		return 100 * 365 * 24 * time.Hour, 0
	}
	wait = max(p.timeout/10, 5*time.Second)
	return p.timeout + max(wait, time.Minute), wait
}

func runOne(ctx context.Context, p plan, rn run, path, dir, bin string, w io.Writer) (int, bool) {
	now := rn.now
	conv, cerr := convert(ctx, rn.tool, dir, path, rn.environ, now)
	if cerr != nil {
		return 0, false
	}
	var buf bytes.Buffer
	out := io.MultiWriter(conv, &buf)
	kill, wait := p.deadlines()
	runCtx, cancel := context.WithTimeout(ctx, kill)
	defer cancel()
	c := within(exec.CommandContext(runCtx, bin, p.binArgs()...), dir, rn.environ)
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = wait
	signaled, killed := false, false
	c.Cancel = func() error {
		if traceSignal == nil {
			err := c.Process.Kill()
			killed = err == nil
			return err
		}
		err := c.Process.Signal(traceSignal)
		signaled = err == nil
		return err
	}
	t0 := now()
	err := trace.Run(ctx, c)
	data := buf.Bytes()
	t := fmt.Sprintf("%.3fs", now().Sub(t0).Seconds())
	if err == nil {
		norun := ""
		if bytes.HasPrefix(data, noTestsToRun[1:]) || bytes.Contains(data, noTestsToRun) {
			norun = " [no tests to run]"
		}
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			_, _ = out.Write([]byte("\n"))
		}
		_, _ = fmt.Fprintf(out, "ok  \t%s\t%s%s\n", path, t, norun)
	} else {
		switch {
		case signaled:
			_, _ = fmt.Fprintf(out, "*** Test killed with %v: ran too long (%v).\n", traceSignal, kill)
		case killed:
			_, _ = fmt.Fprintf(out, "*** Test killed: ran too long (%v).\n", kill)
		case errors.Is(err, exec.ErrWaitDelay):
			_, _ = fmt.Fprintf(out, "*** Test I/O incomplete %v after exiting.\n", wait)
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) || !ee.Exited() || len(data) == 0 {
			_, _ = fmt.Fprintf(out, "%s\n", err)
		} else if !bytes.HasSuffix(data, []byte("\n")) {
			_, _ = out.Write([]byte("\n"))
		}
		_, _ = fmt.Fprintf(out, "\x16FAIL\t%s\t%s\n", path, t)
	}
	if ferr := conv.finish(w, err); ferr != nil || err != nil {
		return 1, true
	}
	return 0, true
}
