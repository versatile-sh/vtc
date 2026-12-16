package app

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func (t ciTarget) modular() bool {
	return len(t.routing.Modules) > 0
}

func (t ciTarget) refuseModular(affected, selectFrom, build bool) error {
	switch {
	case affected:
		return badUsage(fmt.Sprintf("task %q has modules, which --affected cannot map changed files across yet (fix: drop --affected, or plan the modules one task each)", t.step.ID))
	case selectFrom:
		return badUsage(fmt.Sprintf("task %q has modules, which --select-from cannot map a selection across yet (fix: drop --select-from)", t.step.ID))
	case build:
		return badUsage(fmt.Sprintf("task %q has modules, which --build and binaries: build cannot build in one pass yet (fix: drop them)", t.step.ID))
	}
	return nil
}

func listModules(ctx context.Context, t ciTarget) ([]ci.TestFiles, []ci.Module, error) {
	if !t.modular() {
		files, err := listTestFiles(ctx, t, t.dir)
		return files, nil, err
	}
	mods := t.routing.Modules
	listed := make([][]ci.TestFiles, len(mods))
	errs := make([]error, len(mods))
	var wg sync.WaitGroup
	for i, m := range mods {
		wg.Add(1)
		go func() {
			defer wg.Done()
			listed[i], errs[i] = listTestFiles(ctx, t, filepath.Join(t.dir, m))
		}()
	}
	wg.Wait()
	var files []ci.TestFiles
	var out []ci.Module
	where := map[string]string{}
	for i, m := range mods {
		if errs[i] != nil {
			return nil, nil, fmt.Errorf("module %s: %w", m, errs[i])
		}
		var pkgs []string
		for _, f := range listed[i] {
			if other, dup := where[f.ImportPath]; dup {
				return nil, nil, fmt.Errorf("package %s is listed by the modules %s and %s (fix: make the module directories disjoint)", f.ImportPath, other, m)
			}
			where[f.ImportPath] = m
			pkgs = append(pkgs, f.ImportPath)
		}
		slices.Sort(pkgs)
		files = append(files, listed[i]...)
		out = append(out, ci.Module{Dir: m, Packages: pkgs})
	}
	return files, out, nil
}

func moduleToolchains(ctx context.Context, t ciTarget, first string) string {
	if !t.modular() {
		return first
	}
	var seen []string
	for _, m := range t.routing.Modules {
		out, err := t.base.Run(ctx, filepath.Join(t.dir, m), "go", "env", "GOVERSION", "GOOS", "GOARCH")
		if err != nil {
			return first
		}
		tc := strings.Join(strings.Fields(string(out)), " ")
		if !slices.Contains(seen, tc) {
			seen = append(seen, tc)
		}
	}
	if len(seen) == 1 {
		return seen[0]
	}
	return strings.Join(seen, "; ")
}

type routedRun struct {
	inv   ci.Invocation
	dir   string
	flags []string
	envs  []string
}

func (r routedRun) env(base map[string]string) map[string]string {
	if len(r.envs) == 0 {
		return base
	}
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for _, pair := range r.envs {
		k, v, _ := strings.Cut(pair, "=")
		out[k] = v
	}
	return out
}

func (r routedRun) target(t ciTarget) ciTarget {
	if len(t.wrapper) == 0 || r.dir == "" || r.dir == "." || !strings.Contains(t.wrapper[0], "/") || filepath.IsAbs(t.wrapper[0]) {
		return t
	}
	t.wrapper = slices.Clone(t.wrapper)
	t.wrapper[0] = filepath.Join(t.dir, t.wrapper[0])
	return t
}

func (t ciTarget) route(inv ci.Invocation) []routedRun {
	if !t.modular() && len(t.routing.Rules) == 0 {
		return []routedRun{{inv: inv}}
	}
	var out []routedRun
	index := map[string]int{}
	for _, pkg := range inv.Packages {
		flags, envs := t.routing.Of(pkg)
		dir := t.moduleOf[pkg]
		key := strings.Join([]string{dir, strings.Join(flags, " "), strings.Join(envs, "\x00")}, "\x01")
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			part := inv
			part.Packages = nil
			out = append(out, routedRun{inv: part, dir: dir, flags: flags, envs: envs})
		}
		out[i].inv.Packages = append(out[i].inv.Packages, pkg)
	}
	return out
}

func (t ciTarget) routeAll(invs []ci.Invocation) []routedRun {
	var out []routedRun
	for _, inv := range invs {
		out = append(out, t.route(inv)...)
	}
	return out
}

func (t ciTarget) singleProcess() bool {
	return t.wrapper != nil || pinnedToEngine(t.step)
}
