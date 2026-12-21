// Package spec is the port.Splitter for suites of specs, files or names: whole specs packed into shards by recorded time, for any
// command that writes JUnit and for Cypress.
package spec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	lib "github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/port"
)

// Splitter implements port.Splitter for one of the names of the library, By; Self is the path of vtc, which the shards call back,
// and Shell runs a list command with the environment of a step.
type Splitter struct {
	By    string
	Self  string
	Shell func(env map[string]string) lib.Shell
}

const retried = "passed on retry"

// Options reads the split options of a step, refusing with ErrInvalid those that break a rule.
func Options(step port.Step) (lib.Options, error) {
	if step.Split == nil {
		return lib.Options{}, fmt.Errorf("step %q is not a split step (fix: add split: to the step): %w", step.ID, port.ErrInvalid)
	}
	o, err := lib.ParseOptions(step.Split.By, step.Run, step.Split.Options)
	return o, wrap(step, err)
}

func wrap(step port.Step, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, lib.ErrInvalidInput):
		return fmt.Errorf("step %q: %w: %w", step.ID, port.ErrInvalid, err)
	}
	return fmt.Errorf("step %q: %w", step.ID, err)
}

// List returns the specs of a step of the project at root.
func (s Splitter) List(ctx context.Context, root string, step port.Step, o lib.Options) ([]lib.File, error) {
	var sh lib.Shell
	if s.Shell != nil {
		sh = s.Shell(step.Env)
	}
	files, err := o.List(ctx, filepath.Join(root, step.Dir), sh)
	return files, wrap(step, err)
}

// Whole returns the command that lists the specs where it runs and gives all of them to one shard, so the unsplit run selects the
// specs the shards share out and writes the same results.
func (s Splitter) Whole(step port.Step) ([]string, error) {
	if _, err := Options(step); err != nil {
		return nil, err
	}
	run, err := lib.WholeCommand(s.By, s.Self, step.Split.Options)
	if err != nil {
		return nil, err
	}
	return []string{run}, nil
}

func (s Splitter) plan(ctx context.Context, req port.SplitRequest) ([]lib.File, lib.Layout, port.SplitPlan, error) {
	fail := func(err error) ([]lib.File, lib.Layout, port.SplitPlan, error) {
		return nil, lib.Layout{}, port.SplitPlan{}, wrap(req.Step, err)
	}
	o, err := Options(req.Step)
	if err != nil {
		return nil, lib.Layout{}, port.SplitPlan{}, err
	}
	files, err := s.List(ctx, req.Root, req.Step, o)
	if err != nil {
		return nil, lib.Layout{}, port.SplitPlan{}, err
	}
	packed, err := lib.Pack(lib.Paths(files))
	if err != nil {
		return fail(err)
	}
	if len(req.Only) > 0 {
		files = slices.DeleteFunc(files, func(f lib.File) bool { return !slices.Contains(req.Only, f.Path) })
	}
	in := lib.Input{Unit: o.Unit, Specs: files, Times: req.Times, Count: req.Step.Split.Shards, Target: req.Step.Split.Target, Start: o.Start, Default: o.Default}
	if !o.Timed {
		in.PerSpec = req.Overhead
	}
	if in.Count == 0 && in.Target == 0 {
		in.Count = max(1, req.Fallback)
	}
	layout, err := lib.Build(in)
	if err != nil {
		return fail(err)
	}
	notes := layout.Notes
	if layout.Balanced {
		notes = append([]string{"partitioned by " + layout.Method}, notes...)
	}
	out := port.SplitPlan{Balanced: layout.Balanced, Note: strings.Join(notes, "; "), Units: port.Units{All: lib.Paths(files)}}
	for _, sh := range layout.Shards {
		if len(sh.Specs) == 0 {
			continue
		}
		run, err := o.ShardCommand(s.Self, sh.Specs, packed)
		if err != nil {
			return fail(err)
		}
		out.Shards = append(out.Shards, port.Shard{Run: []string{run}, Estimate: time.Duration(sh.EstimateMS) * time.Millisecond, Units: sh.Specs})
	}
	return files, layout, out, nil
}

// Plan lists the specs, or only those of req.Only, and packs them by recorded time, else by the size of files; a shard is never empty.
func (s Splitter) Plan(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	_, _, out, err := s.plan(ctx, req)
	return out, err
}

// Verify plans like Plan, lists the specs again and fails unless each one is in exactly one shard.
func (s Splitter) Verify(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error) {
	files, layout, out, err := s.plan(ctx, req)
	if err != nil {
		return port.SplitPlan{}, err
	}
	if len(req.Only) == 0 {
		o, err := Options(req.Step)
		if err != nil {
			return port.SplitPlan{}, err
		}
		if files, err = s.List(ctx, req.Root, req.Step, o); err != nil {
			return port.SplitPlan{}, err
		}
	}
	if err := lib.CheckShards(files, layout.Shards); err != nil {
		return out, fmt.Errorf("step %q: %w (fix: make files or list select the same specs every time)", req.Step.ID, err)
	}
	return out, nil
}

// Check fails unless each spec of req.Units ran exactly once across the shards and no other spec ran.
func (Splitter) Check(_ context.Context, req port.SplitRequest, ran []port.ShardResults) error {
	shards := make([][]string, len(ran))
	for i, r := range ran {
		for _, p := range r.Packages {
			shards[i] = append(shards[i], p.Name)
		}
	}
	if err := lib.CheckRan(req.Units.All, shards); err != nil {
		return fmt.Errorf("step %q: %w (fix: read the log of the shard that was given the spec)", req.Step.ID, err)
	}
	return nil
}

// Read parses a results file: each spec as a package with its time, each test with its outcome, and the tests that passed only on a
// retry as flaky. Results with a problem are an error, so they never count as a run.
func (Splitter) Read(results io.Reader, log io.Writer) (port.ShardResults, error) {
	data, err := io.ReadAll(results)
	if err != nil {
		return port.ShardResults{}, fmt.Errorf("read the results: %w (fix: run the step again)", err)
	}
	got, err := lib.ReadResults(data)
	if err != nil {
		return port.ShardResults{}, err
	}
	if len(got.Problems) > 0 {
		return port.ShardResults{}, fmt.Errorf("the results prove nothing: %s", strings.Join(got.Problems, "; "))
	}
	if log == nil {
		log = io.Discard
	}
	out := port.ShardResults{Times: map[string]time.Duration{}}
	for _, u := range got.TimingRun(time.Time{}).Units {
		out.Times[u.Unit] = time.Duration(u.Milliseconds) * time.Millisecond
	}
	for _, s := range got.Specs {
		result := lib.Pass
		if s.Failed() {
			result = lib.Fail
		}
		out.Packages = append(out.Packages, port.TestResult{Name: s.Path, Result: result})
		if s.Error != "" {
			fmt.Fprintf(log, "FAIL %s: %s\n", s.Path, s.Error)
		}
		for _, t := range s.Tests {
			name := lib.TestName(s.Path, t)
			out.Tests = append(out.Tests, port.TestResult{Name: name, Result: t.Result, Package: s.Path})
			if t.Flaky() && t.Result == lib.Pass {
				out.Flaky = append(out.Flaky, port.TestResult{Name: name, Result: retried, Package: s.Path})
			}
			fmt.Fprintf(log, "%s %s\n", strings.ToUpper(t.Result), name)
			if t.Result == lib.Fail && t.Message != "" {
				fmt.Fprintf(log, "%s\n", t.Message)
			}
		}
	}
	return out, nil
}
