// Package playwright is the port.Selector for Playwright: the tests whose specs import a changed file, by the import graph of jsgraph.
package playwright

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/port"
	pw "github.com/versatile-sh/shinsoku/split/playwright"
	splitter "github.com/versatile-sh/shinsoku/splitter/playwright"
)

// Name is the name the selector is registered under: select.by in shinsoku.yml.
const Name = "playwright"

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
	reach, err := t.Reached(ctx, filepath.Join(req.Root, req.Step.Dir), o.Args, req.Base, changed, graph)
	if err != nil {
		return port.Selection{}, fmt.Errorf("playwright selector: %w", err)
	}
	if reach.All {
		return port.Selection{All: true, Reason: reach.Reason}, nil
	}
	units := reach.Listing.IDs()
	return port.Selection{Units: units, Reason: fmt.Sprintf("%d tests import a changed file", len(units))}, nil
}

// Validate refuses a step that is not split by playwright: the selection names the tests of that split.
func (Selector) Validate(step port.Step) error {
	_, err := options(step)
	return err
}

func options(step port.Step) (splitter.Options, error) {
	if step.Split == nil || step.Split.By != splitter.Name {
		return splitter.Options{}, fmt.Errorf("step %q selects by playwright but is not split by playwright (fix: add split: {by: playwright}): %w", step.ID, port.ErrInvalid)
	}
	if step.Select != nil && len(step.Select.Options) > 0 {
		return splitter.Options{}, fmt.Errorf("step %q: the playwright selector takes no options; it uses the split's args: %w", step.ID, port.ErrInvalid)
	}
	return splitter.ParseOptions(step)
}
