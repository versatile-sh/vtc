// Package gotest is the port.Selector for Go: the packages a change reaches, through the reverse closure of go list -deps -test.
package gotest

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	splitter "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

// Name is the name the selector is registered under: select.by in shinsoku.yml.
const Name = "gotest"

// Selector implements port.Selector over the go tool, which it runs through Runner; Narrower, when set, cuts the
// selected packages of a step split by gotest to the tests that reach the change.
type Selector struct {
	Runner   gotest.Runner
	Engine   Engine
	Narrower Narrower
}

// The values of the select option engine: GoList is the go list closure of this package, and VxC the default, the vxc
// selection answered by the Engine field.
const (
	GoList = "golist"
	VxC    = "vxc"
)

// Engine answers a package-level selection in place of go list. A non-empty declined says why the request does not apply
// and the go list answer holds, with that reason added; any other doubt must come back as All.
type Engine interface {
	Select(ctx context.Context, req port.SelectRequest, dir string, packages, flags []string) (sel port.Selection, declined string)
}

// EngineOf is the engine a step selects with: its select option engine, vxc when unset.
func EngineOf(step port.Step) string {
	if step.Select != nil {
		if v := step.Select.Options["engine"]; len(v) == 1 {
			return v[0]
		}
	}
	return VxC
}

// NarrowRequest is one test-level question: the step's folder, its package patterns and go test flags, the git revision
// the change is against and the changed files, absolute.
type NarrowRequest struct {
	Dir      string
	Packages []string
	Flags    []string
	Base     string
	Changed  []string
}

// Narrowing is a test-level answer: All when the change reaches every package, else the Whole packages, the Tests of
// others, and compile only for the rest; Engine names the analysis and its version, Reason says why in words.
type Narrowing struct {
	All    bool
	Whole  []string
	Tests  map[string][]string
	Engine string
	Reason string
}

// Narrower answers which tests of the selected packages a change reaches; an error keeps the package-level selection.
type Narrower interface {
	Narrow(ctx context.Context, req NarrowRequest) (Narrowing, error)
}

type envRunner interface {
	WithEnv(env map[string]string) gotest.Runner
}

type options struct {
	packages []string
	flags    string
}

// Select lists the packages of the step with go list -deps -test, under the step's env, and returns those the changed files
// reach, or All when unsure; options packages and flags default to those of a gotest split on the same step.
func (s Selector) Select(ctx context.Context, req port.SelectRequest) (port.Selection, error) {
	o, err := parse(req.Step)
	if err != nil {
		return port.Selection{}, err
	}
	dir := filepath.Join(req.Root, req.Step.Dir)
	var sel port.Selection
	declined := ""
	engine := s.Engine != nil && EngineOf(req.Step) == VxC
	if engine {
		sel, declined = s.Engine.Select(ctx, req, dir, o.packages, strings.Fields(o.flags))
	}
	if !engine || declined != "" {
		g, err := s.lister(req.Step, o)
		if err != nil {
			return port.Selection{}, err
		}
		a := g.Affected(ctx, req.Root, dir, o.packages, req.Changed, req.Strict)
		sel = port.Selection{All: a.All, Units: a.Packages, Others: a.Others, Reason: a.Reason}
		if declined != "" {
			sel.Reason += "; go list answered, vxc declined: " + declined
		}
	}
	if s.Narrower == nil || sel.All || len(sel.Units) == 0 || req.Base == "" || len(req.Step.Env) > 0 || req.Step.Isolate != "" || req.Step.Split == nil || req.Step.Split.By != Name {
		return sel, nil
	}
	changed := make([]string, len(req.Changed))
	for i, f := range req.Changed {
		changed[i] = filepath.Join(req.Root, filepath.FromSlash(f))
	}
	n, err := s.Narrower.Narrow(ctx, NarrowRequest{Dir: filepath.Join(req.Root, req.Step.Dir), Packages: o.packages, Flags: strings.Fields(o.flags), Base: req.Base, Changed: changed})
	return Narrow(sel, n, err), nil
}

// Narrow applies a test-level answer to a package-level selection: an error keeps sel, All widens it to every package,
// else each selected package runs whole, its listed tests, or compiles only.
func Narrow(sel port.Selection, n Narrowing, err error) port.Selection {
	switch {
	case err != nil:
		sel.Reason += "; test level skipped: " + err.Error()
		return sel
	case n.All:
		return port.Selection{All: true, Reason: n.Engine + ": " + n.Reason, Selector: sel.Selector}
	}
	tests := map[string][]string{}
	whole, count, build := 0, 0, 0
	for _, u := range sel.Units {
		names := n.Tests[u]
		switch {
		case slices.Contains(n.Whole, u):
			whole++
		case len(names) > 0:
			tests[u] = slices.Clone(names)
			count += len(names)
		default:
			tests[u] = []string{}
			build++
		}
	}
	if len(tests) == 0 {
		sel.Reason += "; " + n.Engine + ": every test of each package reached"
		return sel
	}
	sel.Tests = tests
	sel.Reason += fmt.Sprintf("; %s: %d tests in %d packages, %d whole, %d compiled only", n.Engine, count, len(tests)-build, whole, build)
	return sel
}

// Validate refuses select options the selector does not take, and on a step split by gotest, packages or flags that
// differ from the split's: the selection must list the same packages, built the same way, as the shards it narrows.
func (Selector) Validate(step port.Step) error {
	_, err := parse(step)
	return err
}

// Packages lists the packages of the step, under its env and build flags, that a pattern of patterns matches; no patterns
// lists them all. A pattern that starts with . is relative to root, the project root, whatever the dir of the step.
func (s Selector) Packages(ctx context.Context, step port.Step, root string, patterns []string) ([]string, error) {
	o, err := parse(step)
	if err != nil {
		return nil, err
	}
	g, err := s.lister(step, o)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, step.Dir)
	all, err := g.ListPackages(ctx, dir, o.packages)
	if err != nil || len(patterns) == 0 {
		return all, err
	}
	matched := map[string]bool{}
	for _, p := range patterns {
		got, err := g.ListPackages(ctx, dir, []string{fromRoot(root, dir, p)})
		if err != nil {
			return nil, err
		}
		for _, pkg := range got {
			matched[pkg] = true
		}
	}
	return slices.DeleteFunc(all, func(pkg string) bool { return !matched[pkg] }), nil
}

func fromRoot(root, dir, pattern string) string {
	if !strings.HasPrefix(pattern, ".") {
		return pattern
	}
	rel, err := filepath.Rel(dir, filepath.Join(root, pattern))
	if err != nil {
		return pattern
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return rel
	}
	return "./" + rel
}

func (s Selector) lister(step port.Step, o options) (*gotest.Go, error) {
	if s.Runner == nil {
		return nil, fmt.Errorf("gotest selector: no runner: %w", port.ErrInvalid)
	}
	r := s.Runner
	if e, ok := r.(envRunner); ok && len(step.Env) > 0 {
		r = e.WithEnv(step.Env)
	}
	g, err := gotest.New(gotest.WithBuildFlags(r, gotest.BuildFlags(o.flags)))
	if err != nil {
		return nil, fmt.Errorf("gotest selector: %w", err)
	}
	return g, nil
}

func parse(step port.Step) (options, error) {
	o := options{packages: []string{"./..."}}
	split := step.Split != nil && step.Split.By == Name
	written := ""
	if split {
		if p := step.Split.Options["packages"]; len(p) > 0 {
			o.packages = p
		}
		flags, err := splitter.Flags(step)
		if err != nil {
			return options{}, err
		}
		o.flags, written = flags, normal(step.Split.Options["flags"])
	}
	if step.Select == nil {
		return o, nil
	}
	for key, vals := range step.Select.Options {
		switch key {
		case "packages":
			if len(vals) == 0 {
				return options{}, fmt.Errorf("step %q has an empty select packages list (fix: list package patterns, for example packages: [\"./...\"]): %w", step.ID, port.ErrInvalid)
			}
			if split && !slices.Equal(vals, o.packages) {
				return options{}, differs(step.ID, "packages")
			}
			o.packages = vals
		case "flags":
			if split && normal(vals) != written {
				return options{}, differs(step.ID, "flags")
			}
			if split {
				continue
			}
			o.flags = normal(vals)
			if built := strings.Join(gotest.BuildFlags(o.flags), " "); !split && built != o.flags {
				return options{}, fmt.Errorf("step %q has select flags %q, but only the build flags -tags, -race, -msan, -asan, -mod, -modfile and -overlay reach go list, written literally (fix: keep only those): %w", step.ID, o.flags, port.ErrInvalid)
			}
		case "engine":
			if len(vals) != 1 || (vals[0] != GoList && vals[0] != VxC) {
				return options{}, fmt.Errorf("step %q has select engine %q (fix: use %s or %s): %w", step.ID, strings.Join(vals, " "), GoList, VxC, port.ErrInvalid)
			}
		default:
			return options{}, fmt.Errorf("step %q has the unknown gotest select option %q (fix: gotest takes packages, flags and engine): %w", step.ID, key, port.ErrInvalid)
		}
	}
	return o, nil
}

func normal(vals []string) string {
	return strings.Join(strings.Fields(strings.Join(vals, " ")), " ")
}

func differs(id, key string) error {
	return fmt.Errorf("step %q has select %s that differ from its gotest split, so the selection would list other packages than the shards run (fix: remove select %s; it defaults to the split's): %w", id, key, key, port.ErrInvalid)
}
