// Package playwright is the port.Selector for Playwright: the tests whose specs import a changed file, by the import graph of jsgraph.
package playwright

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	pw "github.com/versatile-sh/vtc/internal/split/playwright"
	splitter "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

// Name is the name the selector is registered under: select.by in shinsoku.yml.
const Name = "playwright"

// CoverageName is the name of the selector that also follows the application sources a spec exercised in a full run: select.by in shinsoku.yml.
const CoverageName = splitter.CoverageName

// Selector implements port.Selector over npx playwright, which it runs through Runner; Now lets the import graph trust stat stamps.
type Selector struct {
	Runner pw.Runner
	Now    port.Clock
}

type envRunner interface {
	WithEnv(env map[string]string) pw.Runner
}

// Select lists the tests the changed files reach, with the arguments of the step's playwright split, or answers All when unsure.
func (s Selector) Select(ctx context.Context, req port.SelectRequest) (port.Selection, error) {
	return s.choose(ctx, req, nil)
}

// Coverage is the playwright selector that also reaches a spec by the application files it exercised in the last full run, once recorded;
// without a usable map it answers as Selector does.
type Coverage struct {
	Selector
	Repo port.Repo
}

// Select lists the tests the changed files reach by import or by recorded coverage, or answers All when unsure.
func (c Coverage) Select(ctx context.Context, req port.SelectRequest) (port.Selection, error) {
	return c.choose(ctx, req, c.Repo)
}

func (s Selector) choose(ctx context.Context, req port.SelectRequest, repo port.Repo) (port.Selection, error) {
	o, err := options(req.Step)
	if err != nil {
		return port.Selection{}, err
	}
	if req.Strict {
		return port.Selection{All: true, Reason: "a strict selection has no base revision to compare with"}, nil
	}
	if req.Base == "" {
		return port.Selection{All: true, Reason: "no base revision to compare with"}, nil
	}
	if len(o.Shared) > 0 {
		return port.Selection{All: true, Reason: "shared projects run in every shard"}, nil
	}
	if s.Runner == nil {
		return port.Selection{}, fmt.Errorf("playwright selector: no runner: %w", port.ErrInvalid)
	}
	r := s.Runner
	if e, ok := r.(envRunner); ok && len(req.Step.Env) > 0 {
		r = e.WithEnv(req.Step.Env)
	}
	t, err := pw.New(r)
	if err != nil {
		return port.Selection{}, fmt.Errorf("playwright selector: %w", err)
	}
	changed := make([]string, len(req.Changed))
	for i, f := range req.Changed {
		changed[i] = filepath.Join(req.Root, filepath.FromSlash(f))
	}
	graph := pw.Graph{CacheDir: filepath.Join(req.Root, ".shinsoku", "jsgraph", req.Step.ID), Now: s.Now}
	dir := filepath.Join(req.Root, req.Step.Dir)
	var cov *pw.Coverage
	note := "import a changed file"
	if repo != nil {
		facts, err := t.Facts(ctx, dir, o.Args, req.Step.Env)
		if err != nil {
			return port.Selection{}, fmt.Errorf("playwright selector: %w", err)
		}
		var why string
		build, err := splitter.ServedBuild(req.Root, req.Step)
		if err != nil {
			return port.Selection{}, err
		}
		if cov, why = pw.OpenCoverage(ctx, repo, req.Root, filepath.Join(req.Root, ".shinsoku"), req.Step.ID, facts, build); cov == nil {
			note = "import a changed file (coverage not used: " + why + ")"
		} else {
			note = "import a changed file or exercised changed application source"
		}
	}
	reach, err := t.ReachedBy(ctx, dir, o.Args, req.Base, changed, graph, cov)
	if err != nil {
		return port.Selection{}, fmt.Errorf("playwright selector: %w", err)
	}
	if reach.All {
		return port.Selection{All: true, Reason: reach.Reason}, nil
	}
	units := reach.Listing.IDs()
	reason := fmt.Sprintf("%d tests %s", len(units), note)
	if len(reach.Skipped) > 0 {
		left := make([]string, len(reach.Skipped))
		for i, s := range reach.Skipped {
			left[i] = fmt.Sprintf("%s (%s)", s.File, s.Reason)
		}
		reason += "; left out, no end-to-end run depends on it: " + strings.Join(left, "; ")
	}
	return port.Selection{Units: units, Reason: reason}, nil
}

// Validate refuses a step that is not split by playwright: the selection names the tests of that split.
func (Selector) Validate(step port.Step) error {
	_, err := options(step)
	return err
}

func options(step port.Step) (splitter.Options, error) {
	if step.Split == nil || step.Split.By != splitter.Name {
		return splitter.Options{}, fmt.Errorf("step %q selects by %s but is not split by playwright (fix: add split: {by: playwright}): %w", step.ID, selectName(step), port.ErrInvalid)
	}
	if step.Select != nil && len(step.Select.Options) > 0 {
		if step.Select.By != CoverageName {
			return splitter.Options{}, fmt.Errorf("step %q: the %s selector takes no options; it uses the split's args: %w", step.ID, selectName(step), port.ErrInvalid)
		}
		if _, err := splitter.BuildOption(step); err != nil {
			return splitter.Options{}, err
		}
	}
	return splitter.ParseOptions(step)
}

func selectName(step port.Step) string {
	if step.Select != nil && step.Select.By != "" {
		return step.Select.By
	}
	return Name
}
