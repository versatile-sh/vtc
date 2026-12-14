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
const Override = "SHINSOKU_VXTEST"

// Request is one go test invocation, the vxtest binary to run it with, or in this process when Binary is empty and InProcess
// is set, and the absolute directory of vxtest's caches.
type Request struct {
	Binary    string
	InProcess bool
	Dir       string
	Args      []string
	Environ   []string
	Stdout    io.Writer
	Stderr    io.Writer
	Cache     string
	Groups    func(pgid int)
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
const InProcessVar = "SHINSOKU_INPROCESS"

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

// Run runs r through vxtest and returns its exit code; fallback runs instead when vxtest cannot run r as go test would.
func Run(ctx context.Context, r Request, fallback func() int) int {
	args, ok := Args(r)
	if !ok {
		return fallback()
	}
	out := &watched{w: r.Stdout, want: requested(r.Args), done: map[string]bool{}}
	errs := &lockedBuffer{}
	if r.Binary == "" {
		return inProcess(ctx, r, args, out, errs, fallback)
	}
	err := trace.Run(ctx, command(ctx, r, args, out, errs))
	var exit *exec.ExitError
	if err != nil && !out.hasWritten() && ctx.Err() == nil && (!errors.As(err, &exit) || exit.ExitCode() == 2) {
		return fallback()
	}
	_, _ = r.Stderr.Write(errs.bytes())
	code := exitCode(err)
	if missing := out.missing(); len(missing) > 0 && ctx.Err() == nil {
		fmt.Fprintf(r.Stderr, "vxtest: no result event for %d of the requested packages: %s\n", len(missing), strings.Join(missing, " "))
		return max(code, 1)
	}
	return code
}

func inProcess(ctx context.Context, r Request, args []string, out *watched, errs *lockedBuffer, fallback func() int) int {
	code := recovered(ctx, r, args, out, errs)
	if code == 2 && !out.hasWritten() && ctx.Err() == nil {
		return fallback()
	}
	_, _ = r.Stderr.Write(errs.bytes())
	if missing := out.missing(); len(missing) > 0 && ctx.Err() == nil {
		fmt.Fprintf(r.Stderr, "vxtest: no result event for %d of the requested packages: %s\n", len(missing), strings.Join(missing, " "))
		return max(code, 1)
	}
	return code
}

func recovered(ctx context.Context, r Request, args []string, out *watched, errs *lockedBuffer) (code int) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(errs, "vxtest: panic: %v\n", p)
			code = panicExit
		}
	}()
	ctx = app.WithEnv(ctx, r.Environ)
	if r.Groups != nil {
		ctx = app.WithProcessGroups(ctx, r.Groups)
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

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.b.Bytes())
}

type watched struct {
	mu    sync.Mutex
	w     io.Writer
	wrote bool
	want  []string
	done  map[string]bool
	line  []byte
}

func (w *watched) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wrote = w.wrote || len(b) > 0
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
		var e struct{ Action, Package, Test string }
		if json.Unmarshal(w.line[:i], &e) == nil && e.Test == "" && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip") {
			w.done[e.Package] = true
		}
		w.line = w.line[i+1:]
	}
}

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
	_, pkgs, ok := split(words)
	if !ok || slices.ContainsFunc(pkgs, func(p string) bool { return strings.Contains(p, "...") || strings.HasPrefix(p, ".") }) {
		return nil
	}
	return pkgs
}

// Args returns the vxtest command line of r, or false when the binary, a word, the environment or the cache keeps r off
// vxtest.
func Args(r Request) ([]string, bool) {
	if (r.Binary == "" && !r.InProcess) || r.Cache == "" || lookup(r.Environ, "GOFLAGS") != "" {
		return nil, false
	}
	flags, pkgs, ok := split(r.Args)
	if !ok {
		return nil, false
	}
	own := []string{"-all", "-no-config", "-remote=", "-build", "native", "-cache", r.Cache}
	return slices.Concat(own, pkgs, []string{"--"}, flags), true
}

func split(words []string) ([]string, []string, bool) {
	json := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			pkgs := words[i:]
			if !json || slices.ContainsFunc(pkgs, func(p string) bool { return strings.HasPrefix(p, "-") }) {
				return nil, nil, false
			}
			return words[:i], pkgs, true
		}
		name, value, has := strings.Cut(strings.TrimLeft(w, "-"), "=")
		switch {
		case slices.Contains(bareFlags, name):
			if has {
				return nil, nil, false
			}
			json = json || name == "json"
		case slices.Contains(valueFlags, name):
			if !has {
				if i+1 >= len(words) {
					return nil, nil, false
				}
				i++
				value = words[i]
			}
			if !valid(name, value) {
				return nil, nil, false
			}
		default:
			return nil, nil, false
		}
	}
	return nil, nil, false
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

// EngineVar is the environment variable that picks the engine of every split go test step: go runs go test, vxtest or empty runs vxtest.
const EngineVar = "SHINSOKU_ENGINE"

// Selected reports whether the vxtest engine runs by default: a vxtest binary is found or vxtest may run in process, and
// EngineVar is not go and, unless it is vxtest, the cache is kept (Warm): an empty one measured slower than go test.
func Selected(environ []string) bool {
	switch lookup(environ, EngineVar) {
	case "vxtest":
		return Find(environ) != "" || InProcessAllowed(environ)
	case "":
		return (Find(environ) != "" || InProcessAllowed(environ)) && Warm(CacheDir(environ))
	}
	return false
}

// Auto is Selected decided once per process and cache directory: a run that finds the engine available but the cache
// empty stays on go test for its whole life and leaves a marker (Note), so only the next run starts the engine.
func Auto(environ []string) bool {
	dir := CacheDir(environ)
	key := strings.Join([]string{dir, lookup(environ, EngineVar), lookup(environ, Override), lookup(environ, InProcessVar), lookup(environ, "PATH")}, "\x00")
	autoMu.Lock()
	defer autoMu.Unlock()
	if d, ok := autoSeen[key]; ok {
		return d
	}
	d := Selected(environ)
	autoSeen[key] = d
	if !d && lookup(environ, EngineVar) == "" && (Find(environ) != "" || InProcessAllowed(environ)) {
		Note(dir)
	}
	return d
}

var (
	autoMu   sync.Mutex
	autoSeen = map[string]bool{}
)

// Note leaves the marker that makes Warm true in dir; it is best effort and costs one small file.
func Note(dir string) {
	if dir == "" {
		return
	}
	if os.MkdirAll(dir, 0o750) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "seen"), nil, 0o600)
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
	return filepath.Join(dir, "shinsoku", "vxtest")
}

// Warm reports whether dir holds at least one entry, which is what an earlier engine run leaves.
func Warm(dir string) bool {
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// EndRun forgets the decisions Auto made, as a new process would; tests use it to simulate the next run.
func EndRun() {
	autoMu.Lock()
	defer autoMu.Unlock()
	clear(autoSeen)
}
