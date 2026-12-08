// Package gobin runs go test -json with test binaries kept between runs, so a package whose build did not change skips its
// link; anything it cannot run the same way as go test runs through go test itself.
package gobin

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

// Request is one go test invocation: the directory it runs in, the words after go test, the process environment, the
// clock, where the output goes and the directory that keeps the test binaries.
type Request struct {
	Dir     string
	Args    []string
	Environ []string
	Now     func() time.Time
	Stdout  io.Writer
	Stderr  io.Writer
	Cache   string
	Self    string
}

var buildBool = []string{"race", "msan", "asan", "x", "work", "a", "trimpath", "modcacherw", "buildvcs"}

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
}

func parse(args []string) (plan, bool) {
	p, ok := parseFlags(args)
	if !ok || len(p.packages) == 0 || slices.ContainsFunc(p.packages, func(a string) bool { return strings.HasPrefix(a, "-") }) {
		return plan{}, false
	}
	return p, true
}

func parseFlags(flags []string) (plan, bool) {
	p := plan{jobs: runtime.GOMAXPROCS(0), timeout: "10m0s"}
	json, countOne := false, false
	for i := 0; i < len(flags); i++ {
		f := flags[i]
		if !strings.HasPrefix(f, "-") {
			p.packages = flags[i:]
			break
		}
		if strings.HasPrefix(f, "-test.") {
			return plan{}, false
		}
		name, value, has := strings.Cut(strings.TrimLeft(f, "-"), "=")
		valued := slices.Contains(buildValue, name) || slices.Contains(testValue, name)
		if valued && !has {
			if i+1 >= len(flags) {
				return plan{}, false
			}
			i++
			value, has = flags[i], true
		}
		word := "-" + name
		if has {
			word += "=" + value
		}
		switch {
		case name == "json" && !has:
			json = true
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
	return p, json && countOne
}

type pkg struct {
	path, dir string
	tests     bool
}

// Job is one go test invocation of a batch: the words after go test and where its stream and errors go.
type Job struct {
	Args   []string
	Stdout io.Writer
	Stderr io.Writer
}

// Run runs the request and returns go test's exit code: the cached binaries when every flag and package allows it, else
// go test with the same words.
func Run(ctx context.Context, r Request) int {
	codes, _ := RunBatch(ctx, r, []Job{{Args: r.Args, Stdout: r.Stdout, Stderr: r.Stderr}})
	return codes[0]
}

// RunBatch runs the jobs one after another, listing and building their packages once, and returns the exit code of each
// and the time the listing and the build took, which a fallback run reports as zero; a job that cannot run from kept binaries runs through go test with the same words.
func RunBatch(ctx context.Context, r Request, jobs []Job) ([]int, time.Duration) {
	codes := make([]int, len(jobs))
	built, ok := batch(ctx, r, jobs, codes)
	if !ok {
		for i, j := range jobs {
			codes[i] = goTest(ctx, forJob(r, j))
		}
		built = 0
	}
	return codes, built
}

func forJob(r Request, j Job) Request {
	r.Args, r.Stdout, r.Stderr = j.Args, j.Stdout, j.Stderr
	return r
}

func batch(ctx context.Context, r Request, jobs []Job, codes []int) (time.Duration, bool) {
	if r.Cache == "" || r.Now == nil || len(jobs) == 0 {
		return 0, false
	}
	plans := make([]plan, len(jobs))
	merged := plan{}
	for i, j := range jobs {
		p, ok := parse(j.Args)
		if !ok || i > 0 && (key(r, p) != key(r, plans[0]) || !slices.Equal(p.list, plans[0].list)) {
			return 0, false
		}
		if len(jobs) > 1 && slices.ContainsFunc(p.packages, pattern) {
			return 0, false
		}
		plans[i] = p
		if i == 0 {
			merged = p
			merged.packages = nil
		}
		for _, name := range p.packages {
			if !slices.Contains(merged.packages, name) {
				merged.packages = append(merged.packages, name)
			}
		}
	}
	if store := filepath.Join(r.Cache, key(r, plans[0])); coldStore(r, store) {
		for i, j := range jobs {
			codes[i] = goTestKeep(ctx, forJob(r, j), store)
		}
		return 0, true
	}
	start := r.Now()
	pkgs, err := list(ctx, r, merged)
	if err != nil {
		return 0, false
	}
	byPath := map[string]pkg{}
	for _, pk := range pkgs {
		byPath[pk.path] = pk
	}
	jobPkgs := make([][]pkg, len(jobs))
	for i, p := range plans {
		if len(jobs) == 1 {
			jobPkgs[i] = pkgs
			continue
		}
		for _, name := range p.packages {
			pk, ok := byPath[name]
			if !ok {
				return 0, false
			}
			jobPkgs[i] = append(jobPkgs[i], pk)
		}
	}
	bins, err := build(ctx, r, merged, pkgs)
	if err != nil {
		return 0, false
	}
	tool, err := testJSON(ctx, r)
	if err != nil {
		return 0, false
	}
	built := r.Now().Sub(start)
	for i, j := range jobs {
		codes[i] = runAll(ctx, forJob(r, j), plans[i], jobPkgs[i], bins, tool)
	}
	return built, true
}

func pattern(name string) bool {
	return strings.Contains(name, "...") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "-")
}

func command(ctx context.Context, r Request, dir, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.Env = slices.Clone(r.Environ)
	if abs, err := filepath.Abs(dir); err == nil {
		c.Env = append(slices.DeleteFunc(c.Env, func(kv string) bool { return strings.HasPrefix(kv, "PWD=") }), "PWD="+abs)
	}
	return c
}

func goTest(ctx context.Context, r Request) int {
	c := command(ctx, r, r.Dir, "go", slices.Concat([]string{"test"}, r.Args)...)
	c.Stdout, c.Stderr = r.Stdout, r.Stderr
	return exitOf(c.Run())
}

func coldStore(r Request, store string) bool {
	if r.Self == "" || runtime.GOOS == "windows" || strings.ContainsAny(r.Self+store, " \t'\"") {
		return false
	}
	kept, _ := filepath.Glob(filepath.Join(store, "*"+testSuffix()))
	return len(kept) == 0
}

func goTestKeep(ctx context.Context, r Request, store string) int {
	args := slices.Concat([]string{"test", "-exec", r.Self + " go-keep " + store}, r.Args)
	c := command(ctx, r, r.Dir, "go", args...)
	c.Stdout, c.Stderr = r.Stdout, r.Stderr
	return exitOf(c.Run())
}

// Keep is the -exec program of a cold go test run: it keeps the test binary of the package in the working directory under
// store, then runs it with the same words.
func Keep(store string, argv, environ []string) int {
	if len(argv) == 0 {
		return 2
	}
	if wd, err := os.Getwd(); err == nil {
		keep(store, argv[0], wd)
	}
	_ = replaceProcess(argv[0], argv, environ)
	return 127
}

func keep(store, bin, dir string) {
	if os.MkdirAll(store, 0o750) != nil {
		return
	}
	final := filepath.Join(store, name(dir))
	tmp := final + "." + strconv.Itoa(os.Getpid())
	if os.Link(bin, tmp) != nil && copyFile(bin, tmp) != nil {
		_ = os.Remove(tmp)
		return
	}
	if os.Rename(tmp, final) != nil {
		_ = os.Remove(tmp)
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(filepath.Clean(from))
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(filepath.Clean(to))
	if err != nil {
		return err
	}
	if err := out.Chmod(0o700); err != nil {
		_ = out.Close()
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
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

func list(ctx context.Context, r Request, p plan) ([]pkg, error) {
	const format = `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{if or .TestGoFiles .XTestGoFiles}}t{{end}}{{"\t"}}{{if or .Error .DepsErrors}}e{{end}}`
	c := command(ctx, r, r.Dir, "go", slices.Concat([]string{"list", "-e", "-f", format}, p.list, p.packages)...)
	out, err := c.Output()
	if err != nil {
		return nil, err
	}
	var pkgs []pkg
	for line := range strings.Lines(string(out)) {
		f := strings.Split(strings.TrimRight(line, "\n"), "\t")
		if len(f) != 4 || f[3] != "" {
			return nil, fmt.Errorf("package %s does not list cleanly", f[0])
		}
		pkgs = append(pkgs, pkg{path: f[0], dir: f[1], tests: f[2] == "t"})
	}
	if len(pkgs) == 0 {
		return nil, errors.New("no package")
	}
	return pkgs, nil
}

func goflags(r Request) string {
	v := ""
	for _, kv := range r.Environ {
		if s, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			v = s
		}
	}
	return v
}

func buildFlags(r Request, p plan) []string {
	if strings.Contains(goflags(r), "ldflags") {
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

func key(r Request, p plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s", r.Dir, strings.Join(buildFlags(r, p), "\x00"), goflags(r))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func name(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(sum[:])[:24] + testSuffix()
}

func build(ctx context.Context, r Request, p plan, pkgs []pkg) (map[string]string, error) {
	store := filepath.Join(r.Cache, key(r, p))
	work := filepath.Join(store, "tmp")
	if err := os.MkdirAll(work, 0o750); err != nil {
		return nil, err
	}
	bins := map[string]string{}
	for _, group := range groups(pkgs) {
		dir, err := os.MkdirTemp(work, "c")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		var paths []string
		planted := map[string]cachedPlant{}
		for _, pk := range group {
			paths = append(paths, pk.path)
			kept := filepath.Join(store, name(pk.dir))
			out := filepath.Join(dir, execName(pk.path)+testSuffix())
			if _, err := os.Stat(kept); err == nil {
				plant, err := plantCached(kept, out)
				if err != nil {
					return nil, err
				}
				planted[pk.path] = plant
			}
		}
		c := command(ctx, r, r.Dir, "go", slices.Concat([]string{"test", "-c", "-o", dir + string(filepath.Separator)}, buildFlags(r, p), paths)...)
		c.Env = append(c.Env, "GOTMPDIR="+work)
		var errs bytes.Buffer
		c.Stdout, c.Stderr = io.Discard, &errs
		if err := c.Run(); err != nil {
			return nil, fmt.Errorf("go test -c: %w: %s", err, errs.String())
		}
		for _, pk := range group {
			out := filepath.Join(dir, execName(pk.path)+testSuffix())
			kept := filepath.Join(store, name(pk.dir))
			replace, err := outputReplaced(planted[pk.path], out)
			if err != nil {
				return nil, err
			}
			if replace {
				if err := replaceFile(out, kept); err != nil {
					return nil, err
				}
			}
			bins[pk.path] = kept
		}
	}
	return bins, nil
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

func groups(pkgs []pkg) [][]pkg {
	var out [][]pkg
	for _, pk := range pkgs {
		if !pk.tests {
			continue
		}
		base := execName(pk.path)
		i := slices.IndexFunc(out, func(g []pkg) bool {
			return !slices.ContainsFunc(g, func(o pkg) bool { return execName(o.path) == base })
		})
		if i < 0 {
			out = append(out, nil)
			i = len(out) - 1
		}
		out[i] = append(out[i], pk)
	}
	return out
}

func testJSON(ctx context.Context, r Request) (string, error) {
	out, err := command(ctx, r, r.Dir, "go", "tool", "-n", "test2json").Output()
	if err != nil {
		return "", err
	}
	tool := strings.TrimSpace(string(out))
	if _, err := os.Stat(tool); err != nil {
		return "", err
	}
	return tool, nil
}

type result struct {
	out  bytes.Buffer
	code int
	done chan struct{}
}

func runAll(ctx context.Context, r Request, p plan, pkgs []pkg, bins map[string]string, tool string) int {
	results := make([]*result, len(pkgs))
	slots := make(chan struct{}, p.jobs)
	var wg sync.WaitGroup
	for i, pk := range pkgs {
		res := &result{done: make(chan struct{})}
		results[i] = res
		wg.Go(func() {
			defer close(res.done)
			if !pk.tests {
				noTests(&res.out, pk.path, r.Now())
				return
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			res.code = runOne(ctx, r, p, pk, bins[pk.path], tool, &res.out)
		})
	}
	code := 0
	for _, res := range results {
		<-res.done
		_, _ = r.Stdout.Write(res.out.Bytes())
		if res.code != 0 {
			code = 1
		}
	}
	wg.Wait()
	return code
}

type event struct {
	Time    time.Time `json:"Time"`
	Action  string    `json:"Action"`
	Package string    `json:"Package"`
	Test    string    `json:"Test,omitempty"`
	Output  string    `json:"Output,omitempty"`
	Type    string    `json:"OutputType,omitempty"`
	Elapsed *float64  `json:"Elapsed,omitempty"`
}

func noTests(w io.Writer, path string, now time.Time) {
	zero := 0.0
	enc := json.NewEncoder(w)
	_ = enc.Encode(event{Time: now, Action: "start", Package: path})
	_ = enc.Encode(event{Time: now, Action: "output", Package: path, Output: "?   \t" + path + "\t[no test files]\n"})
	_ = enc.Encode(event{Time: now, Action: "skip", Package: path, Elapsed: &zero})
}

func runOne(ctx context.Context, r Request, p plan, pk pkg, bin, tool string, w io.Writer) int {
	args := slices.Concat([]string{"-p", pk.path, "-t", bin, "-test.v=test2json", "-test.paniconexit0", "-test.timeout=" + p.timeout}, p.test)
	c := command(ctx, r, pk.dir, tool, args...)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	start := r.Now()
	code := exitOf(c.Run())
	end := r.Now()
	summarize(w, out.Bytes(), pk.path, code, end.Sub(start), end)
	return code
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
	resulted := map[string]bool{}
	for l := range strings.Lines(string(stream)) {
		var ev summary
		if json.Unmarshal([]byte(l), &ev) != nil {
			ev = summary{}
		}
		if ev.Test != "" && ev.Action == "output" && strings.HasPrefix(strings.TrimLeft(ev.Output, " "), "--- ") {
			resulted[ev.Test] = true
		}
		if ev.Test != "" && ev.Action == "fail" && !resulted[ev.Test] {
			continue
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
			kind := ""
			if evs[i].Action == "fail" {
				word, kind = "FAIL", "frame"
			}
			line, _ := json.Marshal(event{Time: evs[i].Time, Action: "output", Package: path, Output: fmt.Sprintf("%s\t%s\t%.3fs\n", word, path, evs[i].Elapsed), Type: kind})
			_, _ = fmt.Fprintf(w, "%s\n", line)
		}
		_, _ = fmt.Fprintf(w, "%s\n", l)
	}
}
