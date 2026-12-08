// Package gobin runs go test with each package's test binary kept between runs: go itself names the binary with -o and
// links it again only when its build ID changes; words it cannot keep binaries for run through plain go test.
package gobin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"time"

	"github.com/versatile-sh/shinsoku/tmpslot"
	"github.com/versatile-sh/shinsoku/trace"
)

// Request is one go test invocation: the directory it runs in, the words after go test, the process environment, where
// the output goes, the directory that keeps the test binaries and the clock that paces their pruning.
type Request struct {
	Dir     string
	Args    []string
	Environ []string
	Stdout  io.Writer
	Stderr  io.Writer
	Cache   string
	Now     func() time.Time
}

var buildBool = []string{"race", "msan", "asan", "trimpath", "modcacherw", "buildvcs"}

var buildValue = []string{"tags", "vet", "mod", "modfile", "overlay", "gcflags", "asmflags", "p"}

var testBool = []string{"short", "fullpath", "benchmem", "json", "v"}

var testValue = []string{"count", "parallel", "shuffle", "cpu", "timeout", "run", "skip", "benchtime", "blockprofilerate",
	"memprofilerate", "mutexprofilefraction"}

const argLimit = 30000

type plan struct {
	build    []string
	flags    []string
	packages []string
}

func parse(args []string) (plan, bool) {
	p := plan{}
	countOne := false
	for i := 0; i < len(args); i++ {
		f := args[i]
		if !strings.HasPrefix(f, "-") {
			p.flags, p.packages = args[:i], args[i:]
			break
		}
		name, value, has := strings.Cut(strings.TrimLeft(f, "-"), "=")
		valued := slices.Contains(buildValue, name) || slices.Contains(testValue, name)
		if valued && !has {
			if i+1 >= len(args) {
				return plan{}, false
			}
			i++
			value = args[i]
		}
		switch {
		case slices.Contains(buildBool, name), slices.Contains(buildValue, name):
			p.build = append(p.build, name+"="+value)
		case name == "count":
			countOne = value == "1"
		case slices.Contains(testBool, name), slices.Contains(testValue, name):
		default:
			return plan{}, false
		}
	}
	if !countOne || len(p.packages) == 0 || slices.ContainsFunc(p.packages, pattern) {
		return plan{}, false
	}
	return p, true
}

func pattern(name string) bool {
	return strings.Contains(name, "...") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "/") ||
		strings.HasPrefix(name, "-") || strings.Contains(name, "@") || filepath.IsAbs(name)
}

// Run runs the request and returns go test's exit code: go test with -o keeping the binaries when every flag and package
// allows it, else go test with the same words.
func Run(ctx context.Context, r Request) int {
	p, ok := parse(r.Args)
	if !ok || r.Cache == "" || !keepable(r) {
		return goTest(ctx, r, nil, r.Args)
	}
	base := filepath.Join(r.Cache, key(r, p))
	slot, err := tmpslot.Keep(base)
	if err != nil {
		return goTest(ctx, r, nil, r.Args)
	}
	defer func() { _ = slot.Release() }()
	if r.Now != nil && pruneDue(r.Cache, r.Now()) {
		prune(r.Cache, r.Now(), keepFor, keepBytes)
	}
	dirty := filepath.Join(slot.Path, "running")
	if _, err := os.Lstat(dirty); err == nil {
		if tmpslot.RemoveAll(slot.Path) != nil || os.Mkdir(slot.Path, 0o700) != nil {
			return goTest(ctx, r, nil, r.Args)
		}
	}
	gs := groups(p.packages)
	outs := make([]string, len(gs))
	for i := range gs {
		outs[i] = filepath.Join(slot.Path, strconv.Itoa(i))
		if err := os.MkdirAll(outs[i], 0o700); err != nil {
			return goTest(ctx, r, nil, r.Args)
		}
	}
	if err := os.WriteFile(dirty, nil, 0o600); err != nil {
		return goTest(ctx, r, nil, r.Args)
	}
	seed(base, slot.Path, gs, outs)
	code, clean := 0, true
	for i, group := range gs {
		extra := []string{"-o", outs[i] + string(filepath.Separator), "-ldflags=-s -w"}
		c, err := run(ctx, r, extra, slices.Concat(p.flags, group))
		code = max(code, c)
		clean = clean && exited(ctx, err)
	}
	if clean {
		_ = os.Remove(dirty)
	}
	return code
}

func seed(base, own string, gs [][]string, outs []string) {
	if runtime.GOOS == "windows" {
		return
	}
	need := map[string]string{}
	for i, g := range gs {
		for _, pk := range g {
			name := execName(pk) + ".test"
			if t := filepath.Join(outs[i], name); !exists(t) {
				need[t] = name
			}
		}
	}
	for n := 0; n < tmpslot.MaxSlots && len(need) > 0; n++ {
		other, ok := tmpslot.Peek(base, n)
		if !ok {
			continue
		}
		if other.Path != own && !exists(filepath.Join(other.Path, "running")) {
			for target, name := range need {
				found, _ := filepath.Glob(filepath.Join(other.Path, "*", name))
				if slices.ContainsFunc(found, func(src string) bool { return os.Link(src, target) == nil }) {
					delete(need, target)
				}
			}
		}
		_ = other.Release()
	}
}

func exists(name string) bool {
	_, err := os.Lstat(name)
	return err == nil
}

func keepable(r Request) bool {
	if env(r, "GO111MODULE") == "off" || strings.Contains(env(r, "GOFLAGS"), "ldflags") {
		return false
	}
	return runtime.GOOS != "windows" || len(strings.Join(r.Args, " "))+len(r.Cache) < argLimit
}

func env(r Request, name string) string {
	v := ""
	for _, kv := range r.Environ {
		if s, ok := strings.CutPrefix(kv, name+"="); ok {
			v = s
		}
	}
	return v
}

func key(r Request, p plan) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s", r.Dir, strings.Join(p.build, "\x00"), env(r, "GOFLAGS"))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func groups(pkgs []string) [][]string {
	var out [][]string
	seen := map[string]int{}
	for _, pk := range pkgs {
		name := execName(pk)
		i := seen[name]
		seen[name] = i + 1
		if i == len(out) {
			out = append(out, nil)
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

func goTest(ctx context.Context, r Request, extra, args []string) int {
	code, _ := run(ctx, r, extra, args)
	return code
}

func run(ctx context.Context, r Request, extra, args []string) (int, error) {
	c := exec.CommandContext(ctx, "go", slices.Concat([]string{"test"}, extra, args)...)
	c.Dir = r.Dir
	c.Env = slices.Clone(r.Environ)
	if abs, err := filepath.Abs(r.Dir); err == nil {
		c.Env = append(slices.DeleteFunc(c.Env, func(kv string) bool { return strings.HasPrefix(kv, "PWD=") }), "PWD="+abs)
	}
	c.Stdout, c.Stderr = r.Stdout, r.Stderr
	err := trace.Run(ctx, c)
	return exitOf(err), err
}

func exited(ctx context.Context, err error) bool {
	var e *exec.ExitError
	return ctx.Err() == nil && (err == nil || errors.As(err, &e) && e.ExitCode() >= 0)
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
