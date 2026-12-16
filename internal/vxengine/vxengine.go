// Package vxengine runs the words of a go test command through an external vxtest binary when every word and the
// environment allow it; anything else, and a vxtest setup failure, runs the fallback, so the result stays go test's.
package vxengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/gobin"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vxc/test/app"
)

// Override is the environment variable naming the vxtest binary to run instead of vxtest on PATH; off runs none.
const Override = "VTC_VXTEST"

// Request is one go test invocation, the vxtest binary to run it with, or in this process when Binary is empty and InProcess
// is set, the absolute directory of vxtest's caches, State, the absolute folder vtc writes its records to while tests run, and
// Overlap, which passes -overlap to a vxtest that knows it, and Debug, which passes -debug to link the test binaries with debug information. Cut lets one that can report it to the file CutReport run a long package, known to
// pass in one process as it is, in several processes. Started is told when a test binary runs, at once for a Binary.
type Request struct {
	Binary    string
	InProcess bool
	Dir       string
	Args      []string
	Environ   []string
	Stdout    io.Writer
	Stderr    io.Writer
	Cache     string
	Overlap   bool
	Debug     bool
	Cut       bool
	CutReport string
	Groups    func(pgid int)
	State     string
	Started   func()
}

const waitDelay = 5 * time.Second

var bareFlags = []string{"json", "short", "race"}

var valueFlags = []string{"count", "p", "timeout", "run", "skip", "parallel", "cpu", "shuffle", "tags", "vet"}

// Find returns the absolute path of the vxtest binary environ selects, Override's or vxtest on environ's PATH, or "" when
// there is none, Override is off or the system is Windows.
func Find(environ []string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	switch name := lookup(environ, Override); {
	case name == "off":
		return ""
	case name != "":
		return executable(name)
	}
	for _, dir := range filepath.SplitList(lookup(environ, "PATH")) {
		if dir == "" {
			continue
		}
		if path := executable(filepath.Join(dir, "vxtest")); path != "" {
			return path
		}
	}
	return ""
}

func executable(path string) string {
	found, err := exec.LookPath(path)
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(found)
	if err != nil {
		return ""
	}
	return abs
}

// InProcessVar set to on lets vxtest run inside this process when recoveryPinned is false.
const InProcessVar = "VTC_INPROCESS"

const (
	recoveryPinned = true
	panicExit      = 3
)

var appTest = app.Test

// InProcessAllowed reports whether vxtest may run inside this process: not on Windows, Override is not off, and the pinned
// vxc recovers every goroutine panic (recoveryPinned) or InProcessVar is on.
func InProcessAllowed(environ []string) bool {
	if runtime.GOOS == "windows" || lookup(environ, Override) == "off" {
		return false
	}
	return recoveryPinned || lookup(environ, InProcessVar) == "on"
}

// Run runs r through vxtest and returns its exit code; a vxtest that refuses r with the build mode scheduled gets it once
// more with go, and fallback runs instead when vxtest cannot run r as go test would.
func Run(ctx context.Context, r Request, fallback func() int) int {
	args, ok := Args(r)
	if !ok {
		return fallback()
	}
	if plain, _ := Args(r.basic()); !slices.Equal(plain, args) {
		next := fallback
		fallback = func() int { return run(ctx, r, plain, next) }
	}
	fell, next := false, fallback
	code := run(ctx, r, args, func() int { fell = true; return next() })
	if p, ok := split(r.Args); ok && !fell && code <= 1 && slices.Contains(args[:5], BuildScheduled) {
		noteWarm(r.Environ, p)
	}
	return code
}

// basic is r as every vxtest understands it: built by go test -c, with no option that an older one lacks.
func (r Request) basic() Request {
	r.Environ = append(slices.Clone(r.Environ), BuildVar+"="+BuildGo)
	r.State, r.Overlap, r.Debug, r.Cut = "", false, false, false
	return r
}

func run(ctx context.Context, r Request, args []string, fallback func() int) int {
	errs := &heldErrors{w: r.Stderr, text: !asJSON(r.Args)}
	out := &watched{w: r.Stdout, first: func() { errs.release(false) }, want: requested(r.Args), done: map[string]bool{}, text: !asJSON(r.Args)}
	if r.Binary != "" && r.Started != nil {
		r.Started()
	}
	if r.Binary == "" {
		return inProcess(ctx, r, args, out, errs, fallback)
	}
	err := trace.Run(ctx, command(ctx, r, args, out, errs))
	var exit *exec.ExitError
	if err != nil && !out.hasWritten() && ctx.Err() == nil && (!errors.As(err, &exit) || exit.ExitCode() == 2) {
		return fallback()
	}
	errs.release(true)
	code := exitCode(err)
	if missing := out.missing(); len(missing) > 0 && ctx.Err() == nil {
		fmt.Fprintf(r.Stderr, "vxtest: no result event for %d of the requested packages: %s\n", len(missing), strings.Join(missing, " "))
		return max(code, 1)
	}
	return code
}

func inProcess(ctx context.Context, r Request, args []string, out *watched, errs *heldErrors, fallback func() int) int {
	code := recovered(ctx, r, args, out, errs)
	if code == 2 && !out.hasWritten() && ctx.Err() == nil {
		return fallback()
	}
	errs.release(true)
	if missing := out.missing(); len(missing) > 0 && ctx.Err() == nil {
		fmt.Fprintf(r.Stderr, "vxtest: no result event for %d of the requested packages: %s\n", len(missing), strings.Join(missing, " "))
		return max(code, 1)
	}
	return code
}

func recovered(ctx context.Context, r Request, args []string, out *watched, errs *heldErrors) (code int) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(errs, "vxtest: panic: %v\n", p)
			code = panicExit
		}
	}()
	ctx = app.WithEnv(ctx, r.Environ)
	if r.State != "" {
		ctx = app.WithOwnFolder(ctx, r.State)
	}
	if r.Groups != nil {
		ctx = app.WithProcessGroups(ctx, r.Groups)
	}
	if r.Started != nil {
		ctx = app.WithTestStarted(ctx, r.Started)
	}
	return appTest(ctx, r.Dir, args, out, errs)
}

func exitCode(err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return exit.ExitCode()
	}
	return 1
}

func command(ctx context.Context, r Request, args []string, stdout, stderr io.Writer) *exec.Cmd {
	c := gobin.Command(ctx, r.Dir, r.Environ, r.Binary, args...)
	c.Stdout, c.Stderr = stdout, stderr
	c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
	c.WaitDelay = waitDelay
	return c
}

// heldErrors keeps what vxtest writes to standard error until it is released: a fallback drops it, and once vxtest has
// written its first output each line goes out at once, in the order a log shared with standard output has under go test.
// With text output it leaves out the line of its own timings, which go test does not print.
type heldErrors struct {
	mu   sync.Mutex
	w    io.Writer
	held bytes.Buffer
	open bool
	text bool
}

var timingLine = regexp.MustCompile(`^vxtest: [0-9.]+s wall, [0-9.]+s cpu: [^\n]*\n$`)

func (h *heldErrors) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.held.Write(p)
	if h.open {
		return len(p), h.pass(false)
	}
	return len(p), nil
}

func (h *heldErrors) pass(rest bool) error {
	for {
		i := bytes.IndexByte(h.held.Bytes(), 0x0a)
		if i < 0 {
			break
		}
		if line := h.held.Next(i + 1); !h.text || !timingLine.Match(line) {
			if _, err := h.w.Write(line); err != nil {
				return err
			}
		}
	}
	if !rest && h.text {
		return nil
	}
	_, err := h.held.WriteTo(h.w)
	return err
}

// release writes what is held and lets the rest through; end is set once vxtest is over.
func (h *heldErrors) release(end bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.open = true
	_ = h.pass(end)
}

type watched struct {
	mu    sync.Mutex
	w     io.Writer
	first func()
	text  bool
	wrote bool
	want  []string
	done  map[string]bool
	line  []byte
}

func (w *watched) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.wrote && len(b) > 0 {
		w.wrote = true
		w.first()
	}
	w.scan(b)
	return w.w.Write(b)
}

func (w *watched) hasWritten() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wrote
}

func (w *watched) scan(b []byte) {
	if w.want == nil {
		return
	}
	w.line = append(w.line, b...)
	for {
		i := bytes.IndexByte(w.line, 0x0a)
		if i < 0 {
			return
		}
		if w.text {
			w.resultLine(string(w.line[:i]))
			w.line = w.line[i+1:]
			continue
		}
		var e struct{ Action, Package, Test string }
		if json.Unmarshal(w.line[:i], &e) == nil && e.Test == "" && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip") {
			w.done[e.Package] = true
		}
		w.line = w.line[i+1:]
	}
}

func (w *watched) resultLine(line string) {
	verdict, rest, ok := strings.Cut(line, "\t")
	pkg, _, _ := strings.Cut(rest, "\t")
	pkg, _, _ = strings.Cut(pkg, " ")
	if ok && slices.Contains(resultWords, strings.TrimRight(verdict, " ")) {
		w.done[pkg] = true
	}
}

var resultWords = []string{"ok", "FAIL", "?"}

func (w *watched) missing() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, p := range w.want {
		if !w.done[p] {
			out = append(out, p)
		}
	}
	return out
}

func requested(words []string) []string {
	p, ok := split(words)
	if !ok || slices.ContainsFunc(p.pkgs, func(p string) bool { return strings.Contains(p, "...") || strings.HasPrefix(p, ".") }) {
		return nil
	}
	return p.pkgs
}

// Args returns the vxtest command line of r, or false when the binary, a word, the environment or the cache keeps r off
// vxtest.
func Args(r Request) ([]string, bool) {
	if (r.Binary == "" && !r.InProcess) || r.Cache == "" || lookup(r.Environ, "GOFLAGS") != "" {
		return nil, false
	}
	p, ok := split(r.Args)
	if !ok {
		return nil, false
	}
	own := []string{"-all", "-no-config", "-remote=", "-build", buildMode(r.Environ, p), "-cache", r.Cache}
	if r.Binary != "" && r.State != "" {
		own = append(own, "-own-folder", r.State)
	}
	if r.Overlap {
		own = append(own, "-overlap")
	}
	if r.Debug {
		own = append(own, "-debug")
	}
	if r.Cut && r.CutReport != "" {
		own = append(own, "-split=auto", "-split-report", r.CutReport)
	}
	return slices.Concat(own, p.pkgs, []string{"--"}, p.flags), true
}

// Takes reports whether vxtest runs the words of a go test command in environ, a package at least among them, as go test would.
func Takes(words, environ []string) bool {
	_, ok := split(words)
	return ok && lookup(environ, "GOFLAGS") == ""
}

func asJSON(words []string) bool {
	p, ok := split(words)
	return ok && p.json
}

type parsed struct {
	flags, pkgs []string
	json        bool
}

// split reads the words as go test does: flags, packages, and flags again; a word after those belongs to the test binary.
func split(words []string) (parsed, bool) {
	var p parsed
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			if len(p.pkgs) > 0 && !slices.Equal(words[i-len(p.pkgs):i], p.pkgs) {
				return parsed{}, false
			}
			p.pkgs = append(p.pkgs, w)
			continue
		}
		start := i
		name, value, has := strings.Cut(strings.TrimLeft(w, "-"), "=")
		switch {
		case slices.Contains(bareFlags, name):
			if has {
				return parsed{}, false
			}
			p.json = p.json || name == "json"
		case slices.Contains(valueFlags, name):
			if !has {
				if i+1 >= len(words) {
					return parsed{}, false
				}
				i++
				value = words[i]
			}
			if !valid(name, value) {
				return parsed{}, false
			}
		default:
			return parsed{}, false
		}
		p.flags = append(p.flags, words[start:i+1]...)
	}
	return p, len(p.pkgs) > 0
}

func valid(name, value string) bool {
	switch name {
	case "count":
		return value == "1"
	case "p":
		n, err := strconv.Atoi(value)
		return err == nil && n > 0
	}
	return true
}

func lookup(environ []string, key string) string {
	v := ""
	for _, kv := range environ {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// BuildVar is the environment variable that picks how vxtest builds the test binaries: BuildScheduled or BuildGo. Without it
// vxtest gets BuildScheduled, but BuildGo on a CI machine that holds nothing an earlier scheduled build compiled.
const BuildVar = "VTC_VXTEST_BUILD"

// BuildScheduled lets vxtest compile every package as soon as its imports exist; BuildGo builds through go test -c.
const (
	BuildScheduled = "scheduled"
	BuildGo        = "go"
)

func buildMode(environ []string, p parsed) string {
	switch set := lookup(environ, BuildVar); {
	case set == BuildGo, set == "" && cold(environ, p):
		return BuildGo
	}
	return BuildScheduled
}

// EngineVar is the environment variable that picks the engine of every split go test step: go runs go test, vxtest or empty runs vxtest.
const EngineVar = "VTC_ENGINE"

// Selected reports whether the vxtest engine runs by default: a vxtest binary is found or vxtest may run in process, and
// EngineVar is not go. It runs from the first run, cold or warm.
func Selected(environ []string) bool {
	switch lookup(environ, EngineVar) {
	case "vxtest", "":
		return Find(environ) != "" || InProcessAllowed(environ)
	}
	return false
}

// UserCacheDir returns the user cache directory environ names: XDG_CACHE_HOME, or $HOME/.cache on Linux, or the system default.
func UserCacheDir(environ []string) string {
	if dir := lookup(environ, "XDG_CACHE_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	if home := lookup(environ, "HOME"); filepath.IsAbs(home) && runtime.GOOS == "linux" {
		return filepath.Join(home, ".cache")
	}
	dir, _ := os.UserCacheDir()
	return dir
}

// CacheDir returns the directory where the engine keeps its binaries and results, or "" when there is no user cache directory.
func CacheDir(environ []string) string {
	dir := UserCacheDir(environ)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "vtc", "vxtest")
}
