// Package vxc is the test-level Narrower of the gotest selector: the vxc test selection, run in process as a dry run of
// vxtest at test granularity, so a change runs only the tests whose call graph reaches a changed declaration.
package vxc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/selector/gotest"
	"github.com/versatile-sh/vxc/test/app"
	"github.com/versatile-sh/vxc/test/selection"
)

const module = "github.com/versatile-sh/vxc/test"

// Narrower runs the vxc selection for a step; Environ is the environment the steps run under.
type Narrower struct {
	Environ []string
}

// Narrow asks vxc which tests of the step the change since req.Base reaches; it refuses, so the package-level selection
// holds, when vxc fell back, skipped test level, saw other changed files, or the steps set GOFLAGS.
func (n Narrower) Narrow(ctx context.Context, req gotest.NarrowRequest) (gotest.Narrowing, error) {
	if lookup(n.Environ, "GOFLAGS") != "" {
		return gotest.Narrowing{}, errors.New("vxc: the steps set GOFLAGS, which vxc would not build with")
	}
	var out, errs bytes.Buffer
	if code := app.Test(ctx, req.Dir, Args(req), &out, &errs); code != 0 {
		return gotest.Narrowing{}, fmt.Errorf("vxc: exit %d: %s", code, firstLine(errs.String()))
	}
	var plan app.Plan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		return gotest.Narrowing{}, fmt.Errorf("vxc: %w", err)
	}
	top, err := toplevel(req.Dir)
	if err != nil {
		return gotest.Narrowing{}, err
	}
	return FromPlan(plan, top, req.Changed)
}

// Args is the vxtest command line of a narrowing: a JSON dry run at test granularity against req.Base, with no
// configuration file and no cache, the step's patterns, and its go test flags after --.
func Args(req gotest.NarrowRequest) []string {
	args := []string{"-dry-run", "-format", "json", "-granularity", "test", "-no-config", "-no-cache", "-remote=", "-since", req.Base}
	args = append(args, req.Packages...)
	return append(append(args, "--"), req.Flags...)
}

// FromPlan maps a vxc dry-run plan to a Narrowing; top is the resolved repository root vxc's files are relative to,
// and changed the absolute changed files shinsoku saw, each of which vxc must have seen too.
func FromPlan(plan app.Plan, top string, changed []string) (gotest.Narrowing, error) {
	r := plan.Result
	engine := Engine()
	switch {
	case plan.Warning != "":
		return gotest.Narrowing{}, fmt.Errorf("vxc: %s", plan.Warning)
	case slices.ContainsFunc(r.Why, func(t selection.Trigger) bool { return t.Class == "fallback" }):
		return gotest.Narrowing{}, errors.New("vxc: fell back to every package")
	case r.All:
		why := "every package"
		if len(r.Why) > 0 {
			why = fmt.Sprintf("%s file %s selects every package", r.Why[0].Class, r.Why[0].File)
		}
		return gotest.Narrowing{All: true, Engine: engine, Reason: why}, nil
	case plan.Granular == nil:
		return gotest.Narrowing{}, errors.New("vxc: no test-level answer")
	case plan.Granular.Skipped != "":
		return gotest.Narrowing{}, fmt.Errorf("vxc: test level skipped: %s", plan.Granular.Skipped)
	}
	seen := map[string]bool{}
	for _, f := range r.Files {
		seen[filepath.Join(top, filepath.FromSlash(f.File))] = true
	}
	for _, c := range changed {
		if !seen[resolve(c)] {
			return gotest.Narrowing{}, fmt.Errorf("vxc: did not see the changed file %s", c)
		}
	}
	whole := make([]string, 0, len(plan.Granular.Whole))
	for p := range plan.Granular.Whole {
		whole = append(whole, p)
	}
	slices.Sort(whole)
	return gotest.Narrowing{Whole: whole, Tests: plan.Granular.Tests, Engine: engine, Reason: fmt.Sprintf("%d declarations changed", plan.Granular.Changed)}, nil
}

// Engine names the vxc test module this build links, with its version.
func Engine() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == module {
				return "vxc/test " + d.Version
			}
		}
	}
	return "vxc/test"
}

func toplevel(dir string) (string, error) {
	for d := resolve(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("vxc: %s is in no git work tree", dir)
		}
	}
}

func resolve(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		if filepath.Dir(dir) == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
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

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// EnableVar is the environment variable that turns the vxc test-level narrowing on; its value must be vxc.
const EnableVar = "SHINSOKU_SELECT_TESTS"

// Enabled reports whether environ turns the vxc test-level narrowing on; it is off by default.
func Enabled(environ []string) bool {
	return lookup(environ, EnableVar) == "vxc"
}
