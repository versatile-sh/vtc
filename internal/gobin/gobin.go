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

	"github.com/versatile-sh/vtc/internal/trace"
)

// Request is one go test invocation: where it runs, its words, environment, clock and output, the Cache of test binaries
// with its MaxBytes cap (0 means DefaultMaxBytes), and Legacy, the user-cache store of earlier versions.
type Request struct {
	Dir      string
	Args     []string
	Environ  []string
	Now      func() time.Time
	Stdout   io.Writer
	Stderr   io.Writer
	Cache    string
	MaxBytes int64
	Legacy   string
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

// Run runs the request and returns go test's exit code: the cached binaries when every flag and package allows it, else
// go test with the same words.
func Run(ctx context.Context, r Request) int {
	p, ok := parse(r.Args)
	if !ok || r.Cache == "" || r.Now == nil {
		return goTest(ctx, r)
	}
	lctx, listing := trace.Start(ctx, "golist", "go-test")
	pkgs, err := list(lctx, r, p)
	listing.End()
	if err != nil {
		return goTest(ctx, r)
	}
	bctx, building := trace.Start(ctx, "build", "test-binaries")
	bins, err := build(bctx, r, p, pkgs)
	building.Int("packages", int64(len(pkgs)))
	building.End()
	if err != nil {
		return goTest(ctx, r)
	}
	settle(r, key(r, p))
	jctx, locating := trace.Start(ctx, "test2json", "locate")
	tool, err := testJSON(jctx, r)
	locating.End()
	if err != nil {
		return goTest(ctx, r)
	}
	rctx, running := trace.Start(ctx, "run", "test-binaries")
	defer running.End()
	return runAll(rctx, r, p, pkgs, bins, tool)
}

// Command returns name with args run in dir under environ, PWD set to dir, as gobin starts every command.
func Command(ctx context.Context, dir string, environ []string, name string, args ...string) *exec.Cmd {
	return command(ctx, Request{Environ: environ}, dir, name, args...)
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

func list(ctx context.Context, r Request, p plan) ([]pkg, error) {
	const format = `{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{if or .TestGoFiles .XTestGoFiles}}t{{end}}{{"\t"}}{{if or .Error .DepsErrors}}e{{end}}`
	c := command(ctx, r, r.Dir, "go", slices.Concat([]string{"list", "-e", "-f", format}, p.list, p.packages)...)
	out, err := trace.Output(ctx, c)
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
	fmt.Fprintf(h, "%s\x00%s", strings.Join(buildFlags(r, p), "\x00"), goflags(r))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func legacyKey(r Request, p plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s", r.Dir, strings.Join(buildFlags(r, p), "\x00"), goflags(r))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func name(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])[:24] + testSuffix()
}

func build(ctx context.Context, r Request, p plan, pkgs []pkg) (map[string]string, error) {
	store := filepath.Join(r.Cache, key(r, p))
	work := filepath.Join(store, "tmp")
	adopt(r, p, store)
	if err := os.MkdirAll(work, 0o750); err != nil {
		return nil, err
	}
	markUsed(store, strings.Join(buildFlags(r, p), " "), r.Now())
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
			kept := filepath.Join(store, name(pk.path))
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
		if err := trace.Run(ctx, c); err != nil {
			return nil, fmt.Errorf("go test -c: %w: %s", err, errs.String())
		}
		for _, pk := range group {
			out := filepath.Join(dir, execName(pk.path)+testSuffix())
			kept := filepath.Join(store, name(pk.path))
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
	out, err := trace.Output(ctx, command(ctx, r, r.Dir, "go", "tool", "-n", "test2json"))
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

func runOne(ctx context.Context, r Request, p plan, pk pkg, bin, tool string, w io.Writer) int {
	args := slices.Concat([]string{"-p", pk.path, "-t", bin, "-test.v=test2json", "-test.paniconexit0", "-test.timeout=" + p.timeout}, p.test)
	c := command(ctx, r, pk.dir, tool, args...)
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	start := r.Now()
	code := exitOf(trace.Run(ctx, c))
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
