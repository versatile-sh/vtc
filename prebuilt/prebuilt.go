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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Schema is the version of the manifest format.
const Schema = 1

// ManifestFile is the name of the manifest inside a build directory.
const ManifestFile = "manifest.json"

// Manifest binds the binaries of one build to the plan and the go test flags they were built for.
type Manifest struct {
	Schema   int                `json:"schema"`
	Plan     string             `json:"plan"`
	Flags    string             `json:"flags"`
	Packages map[string]Package `json:"packages"`
	Tool     *Tool              `json:"test2json,omitempty"`
}

// Tool is the test2json the build copied, which go otherwise compiles on demand into the build cache of every shard.
type Tool struct {
	Binary string `json:"binary"`
	SHA256 string `json:"sha256"`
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
}

// ErrFlags reports go test flags whose binaries cannot be run the way go test runs them.
var ErrFlags = errors.New("the go test flags need go test itself (only -count=1 runs with build and test flags go test passes on)")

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
	timeout           string
	json              bool
}

func parse(words []string) (plan, bool) {
	p := plan{jobs: runtime.GOMAXPROCS(0), timeout: "10m0s"}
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
		case name == "v":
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
			p.timeout = value
		case name == "count":
			countOne = value == "1"
			p.test = append(p.test, "-test."+word[1:])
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
	m := Manifest{Schema: Schema, Plan: r.Plan, Flags: r.Flags, Packages: map[string]Package{}}
	built := Built{}
	for g, group := range groups(pkgs) {
		out := filepath.Join(r.Out, "g"+strconv.Itoa(g))
		var paths []string
		for _, pk := range group {
			paths = append(paths, pk.path)
		}
		c := goCommand(ctx, r.Dir, r.Environ, slices.Concat([]string{"test", "-c", "-o", out + string(filepath.Separator)}, buildFlags(r.Environ, p), paths)...)
		c.Stdout, c.Stderr = io.Discard, io.Discard
		if c.Run() != nil {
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
	m.Tool = copyTool(ctx, r)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Built{}, err
	}
	return built, os.WriteFile(filepath.Join(r.Out, ManifestFile), append(data, '\n'), 0o600)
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
	out, err := c.Output()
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

// Run runs the request and returns go test's exit code: each package from its built binary when the manifest has it
// with the same digest, otherwise through go test with the same flags.
func Run(ctx context.Context, r RunRequest) int {
	p, ok := parse(r.Args)
	if !ok || !p.json || len(p.packages) == 0 || r.Now == nil {
		return goTest(ctx, r, r.Args, r.Stdout)
	}
	m, err := Load(r.Build)
	if err != nil {
		return goTest(ctx, r, r.Args, r.Stdout)
	}
	if shippedTool(r.Build, m.Tool) != nil {
		return goTest(ctx, r, r.Args, r.Stdout)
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
				noTests(&res.out, path, r.Now())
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
				res.code = goTest(ctx, r, slices.Concat(flags, []string{path}), &res.out)
				return
			}
			res.code = runOne(ctx, r, p, path, filepath.Join(r.Dir, filepath.FromSlash(e.Dir)), bin, &res.out)
		})
	}
	code := 0
	for _, res := range results {
		<-res.done
		_, _ = r.Stdout.Write(res.out.Bytes())
		code = max(code, res.code)
	}
	wg.Wait()
	return code
}

type result struct {
	out  bytes.Buffer
	code int
	done chan struct{}
}

func goTest(ctx context.Context, r RunRequest, args []string, stdout io.Writer) int {
	c := goCommand(ctx, r.Dir, r.Environ, slices.Concat([]string{"test"}, args)...)
	c.Stdout, c.Stderr = stdout, r.Stderr
	return exitOf(c.Run())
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

func copyTool(ctx context.Context, r BuildRequest) *Tool {
	out, err := goCommand(ctx, r.Dir, r.Environ, "tool", "-n", "test2json").Output()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Clean(strings.TrimSpace(string(out))))
	if err != nil {
		return nil
	}
	if err := os.WriteFile(filepath.Join(r.Out, toolName()), data, 0o600); err != nil {
		return nil
	}
	sum := sha256.Sum256(data)
	return &Tool{Binary: toolName(), SHA256: hex.EncodeToString(sum[:])}
}

func toolName() string {
	return "test2json" + strings.TrimPrefix(testSuffix(), ".test")
}

func shippedTool(build string, t *Tool) error {
	if t == nil || t.Binary != toolName() {
		return errors.New("no test2json in the build")
	}
	name := filepath.Join(build, toolName())
	sum, err := digest(name)
	if err != nil {
		return err
	}
	if sum != t.SHA256 {
		return errors.New("test2json changed")
	}
	return executable(name)
}

type event struct {
	Time    time.Time `json:"Time"`
	Action  string    `json:"Action"`
	Package string    `json:"Package"`
	Output  string    `json:"Output,omitempty"`
	Elapsed *float64  `json:"Elapsed,omitempty"`
}

func noTests(w io.Writer, path string, now time.Time) {
	zero := 0.0
	enc := json.NewEncoder(w)
	_ = enc.Encode(event{Time: now, Action: "start", Package: path})
	_ = enc.Encode(event{Time: now, Action: "output", Package: path, Output: "?   \t" + path + "\t[no test files]\n"})
	_ = enc.Encode(event{Time: now, Action: "skip", Package: path, Elapsed: &zero})
}

func runOne(ctx context.Context, r RunRequest, p plan, path, dir, bin string, w io.Writer) int {
	args := slices.Concat([]string{"-p", path, "-t", bin, "-test.v=test2json", "-test.paniconexit0", "-test.timeout=" + p.timeout}, p.test)
	c := within(exec.CommandContext(ctx, filepath.Join(r.Build, toolName()), args...), dir, r.Environ)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	start := r.Now()
	code := exitOf(c.Run())
	end := r.Now()
	summarize(w, out.Bytes(), path, code, end.Sub(start), end)
	if code != 0 {
		return 1
	}
	return 0
}

func summarize(w io.Writer, stream []byte, path string, code int, took time.Duration, now time.Time) {
	type summary struct {
		Time    time.Time
		Action  string
		Test    string
		Output  string
		Elapsed float64
	}
	var lines []string
	var evs []summary
	last := -1
	for l := range strings.Lines(string(stream)) {
		var ev summary
		if json.Unmarshal([]byte(l), &ev) != nil {
			ev = summary{}
		}
		if ev.Test == "" && ev.Action == "output" && strings.HasPrefix(ev.Output, "test2json: exit status ") {
			line, _ := json.Marshal(event{Time: ev.Time, Action: "output", Package: path, Output: strings.TrimPrefix(ev.Output, "test2json: ")})
			l = string(line)
		}
		if ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail") {
			last = len(lines)
		}
		lines = append(lines, strings.TrimSuffix(l, "\n"))
		evs = append(evs, ev)
	}
	if last < 0 {
		action, elapsed := "pass", took.Seconds()
		if code != 0 {
			action = "fail"
		}
		line, _ := json.Marshal(event{Time: now, Action: action, Package: path, Elapsed: &elapsed})
		last = len(lines)
		lines = append(lines, string(line))
		evs = append(evs, summary{Time: now, Action: action, Elapsed: elapsed})
	}
	for i, l := range lines {
		if i == last {
			word := "ok  "
			if evs[i].Action == "fail" {
				word = "FAIL"
			}
			line, _ := json.Marshal(event{Time: evs[i].Time, Action: "output", Package: path, Output: fmt.Sprintf("%s\t%s\t%.3fs\n", word, path, evs[i].Elapsed)})
			_, _ = fmt.Fprintf(w, "%s\n", line)
		}
		_, _ = fmt.Fprintf(w, "%s\n", l)
	}
}
