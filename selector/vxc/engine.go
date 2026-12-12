package vxc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// Select asks vxc which packages the change since req.Base reaches. It declines (ok false) when vxc cannot see the step
// as the steps run it: no base, step env or isolation, or GOFLAGS set; it answers All whenever it cannot prove.
func (e PackageEngine) Select(ctx context.Context, req port.SelectRequest, dir string, packages, flags []string) (port.Selection, bool) {
	if req.Base == "" || len(req.Changed) == 0 || len(req.Step.Env) > 0 || req.Step.Isolate != "" || lookup(e.Environ, "GOFLAGS") != "" {
		return port.Selection{}, false
	}
	if req.Strict {
		for _, f := range req.Changed {
			if !strings.HasSuffix(f, ".go") {
				return all(f + " is no Go file, and a test of any package may read it"), true
			}
		}
	}
	var out, errs bytes.Buffer
	if code := app.Test(ctx, dir, PackageArgs(packages, flags, req.Base), &out, &errs); code != 0 {
		return all(fmt.Sprintf("vxc exit %d: %s", code, firstLine(errs.String()))), true
	}
	var plan app.Plan
	if err := json.Unmarshal(out.Bytes(), &plan); err != nil {
		return all("vxc output: " + err.Error()), true
	}
	top, err := toplevel(dir)
	if err != nil {
		return all(err.Error()), true
	}
	changed := make([]string, len(req.Changed))
	for i, f := range req.Changed {
		changed[i] = filepath.Join(req.Root, filepath.FromSlash(f))
	}
	return FromPlanPackages(plan, top, changed), true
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
	switch {
	case plan.Warning != "":
		return all(engine + ": " + plan.Warning)
	case slices.ContainsFunc(r.Why, func(t selection.Trigger) bool { return t.Class == "fallback" }):
		return all(engine + ": fell back to every package")
	case r.All:
		why := "every package"
		if len(r.Why) > 0 {
			why = fmt.Sprintf("%s file %s selects every package", r.Why[0].Class, r.Why[0].File)
		}
		return all(engine + ": " + why)
	}
	seen := map[string]bool{}
	for _, f := range r.Files {
		seen[filepath.Join(top, filepath.FromSlash(f.File))] = true
	}
	for _, c := range changed {
		if !seen[resolve(c)] {
			return all(engine + ": did not see the changed file " + c)
		}
	}
	units := make([]string, 0, len(r.Selected))
	for _, s := range r.Selected {
		units = append(units, s.Package)
	}
	slices.Sort(units)
	return port.Selection{Units: units, Reason: fmt.Sprintf("%s: %d of %d packages reached", engine, len(units), r.Total)}
}

func all(reason string) port.Selection {
	return port.Selection{All: true, Reason: reason}
}
