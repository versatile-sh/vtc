package vxc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/vxc/test/app"
	"github.com/versatile-sh/vxc/test/selection"
)

// PackageEngine is the default package-level engine of the gotest selector: the vxc selection run in process as a dry run, so
// a change reaches the packages vxc proves it can fail; Environ is the environment the steps run under.
type PackageEngine struct {
	Environ []string
}

// Selector is the name the ledger records for a selection this engine answered: gotest with the vxc module version.
func Selector() string {
	return "gotest/vxc " + moduleVersion()
}

// Select asks vxc which packages the change since req.Base reaches, under the step env and the process GOFLAGS. It declines,
// with the reason, a request with no base or change or a step that isolates; it answers All when it cannot prove.
func (e PackageEngine) Select(ctx context.Context, req port.SelectRequest, dir string, packages, flags []string) (sel port.Selection, declined string) {
	switch {
	case req.Base == "":
		return port.Selection{}, "no git base to measure the change from"
	case len(req.Changed) == 0:
		return port.Selection{}, "no changed file"
	case req.Step.Isolate != "":
		return port.Selection{}, "the step isolates its run"
	}
	defer func() {
		if r := recover(); r != nil {
			sel, declined = all(fmt.Sprintf("vxc panicked: %v", r)), ""
		}
	}()
	if req.Strict {
		for _, f := range req.Changed {
			if !strings.HasSuffix(f, ".go") {
				return all(f + " is no Go file, and a test of any package may read it"), ""
			}
		}
	}
	var out, errs bytes.Buffer
	var code int
	code = app.Test(scoped(ctx, e.Environ, req.Step.Env), dir, PackageArgs(packages, flags, req.Base), &out, &errs)
	if code != 0 {
		return all(fmt.Sprintf("vxc exit %d: %s", code, firstLine(errs.String()))), ""
	}
	var plan app.Plan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		return all("vxc output: " + err.Error()), ""
	}
	top, err := toplevel(dir)
	if err != nil {
		return all(err.Error()), ""
	}
	changed := make([]string, len(req.Changed))
	for i, f := range req.Changed {
		changed[i] = filepath.Join(req.Root, filepath.FromSlash(f))
	}
	return FromPlanPackages(plan, top, changed), ""
}

// scoped returns ctx carrying the environment the step runs under: environ with the step's own variables laid over it. With
// neither, ctx is returned and vxc runs under the process environment.
func scoped(ctx context.Context, environ []string, step map[string]string) context.Context {
	if len(environ) == 0 && len(step) == 0 {
		return ctx
	}
	base := environ
	if len(base) == 0 {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+len(step))
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); !hasKey(step, k) {
			out = append(out, kv)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(step)) {
		out = append(out, k+"="+step[k])
	}
	return app.WithEnv(ctx, out)
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// PackageArgs is the vxtest command line of a package-level selection: a JSON dry run against base, with no
// configuration file and no cache, the patterns, and the go test flags after --.
func PackageArgs(packages, flags []string, base string) []string {
	args := []string{"-dry-run", "-format", "json", "-granularity", "package", "-no-config", "-no-cache", "-remote=", "-since", base}
	args = append(args, packages...)
	return append(append(args, "--"), flags...)
}

// FromPlanPackages maps a vxc dry-run plan to a package-level selection; top is the resolved repository root vxc's files
// are relative to and changed the absolute changed files vtc saw, each of which vxc must have seen too, else All.
func FromPlanPackages(plan app.Plan, top string, changed []string) port.Selection {
	r := plan.Result
	engine := Engine()
	sel := func(s port.Selection) port.Selection {
		s.Selector = Selector()
		return s
	}
	switch {
	case plan.Warning != "":
		return sel(all(engine + ": " + plan.Warning))
	case slices.ContainsFunc(r.Why, func(t selection.Trigger) bool { return t.Class == "fallback" }):
		return sel(all(engine + ": fell back to every package"))
	case r.All:
		why := "every package"
		if len(r.Why) > 0 {
			why = fmt.Sprintf("%s file %s selects every package", r.Why[0].Class, r.Why[0].File)
		}
		return sel(all(engine + ": " + why))
	}
	seen := map[string]bool{}
	for _, f := range r.Files {
		seen[filepath.Join(top, filepath.FromSlash(f.File))] = true
	}
	for _, c := range changed {
		if !seen[resolve(c)] {
			return sel(all(engine + ": did not see the changed file " + c))
		}
	}
	units := make([]string, 0, len(r.Selected))
	for _, s := range r.Selected {
		units = append(units, s.Package)
	}
	slices.Sort(units)
	return sel(port.Selection{Units: units, Reason: fmt.Sprintf("%s: %d of %d packages reached", engine, len(units), r.Total)})
}

func all(reason string) port.Selection {
	return port.Selection{All: true, Reason: reason, Selector: Selector()}
}
