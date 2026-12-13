package app

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

type coverWatch struct {
	step     port.Step
	units    []string
	head     string
	dirty    []string
	raws     []string
	left     []string
	narrowed bool
	served   playwright.ServedBuild
	start    string
	notes    []string
}

func (env Env) repoState(ctx context.Context) (string, []string, bool) {
	git, ok := env.Registry.Repo.Head(ctx, env.Dir)
	if !ok || git.Head == "" {
		return "", nil, false
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, "HEAD")
	if err != nil || ch.Unknown != "" {
		return "", nil, false
	}
	files := make([]string, 0, len(ch.Files))
	for _, f := range ch.Files {
		if f != stateDir && !strings.HasPrefix(f, stateDir+"/") {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return git.Head, files, true
}

func (c *collector) watching(ctx context.Context, step string, req port.SplitRequest, p port.SplitPlan) {
	if req.Step.Select == nil || req.Step.Select.By != playwrightsplit.CoverageName || p.Whole {
		return
	}
	head, dirty, ok := c.env.repoState(ctx)
	if !ok {
		return
	}
	w := &coverWatch{step: req.Step, units: slices.Clone(p.Units.All), head: head, dirty: dirty, narrowed: len(req.Only) > 0 || len(req.OnlyTests) > 0}
	if served, err := playwrightsplit.ServedBuild(c.env.Dir, req.Step); err == nil && served.Dir != "" {
		w.served = served
		if snap, err := cover.ReadBuild(served.Path, served.Dir); err == nil {
			w.start = snap.Build.Digest
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cover[step] = w
}

func (c *collector) raw(step port.Step, results string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if w := c.cover[step.SplitOf]; w != nil {
		w.raws = append(w.raws, results+playwrightsplit.RawSuffix)
	}
}

func (c *collector) learn(ctx context.Context, live io.Writer, step string, shards map[string]port.ShardResults) {
	c.mu.Lock()
	w := c.cover[step]
	delete(c.cover, step)
	c.mu.Unlock()
	if w == nil {
		return
	}
	why := c.store(ctx, w, shards)
	if why != "" {
		fmt.Fprintf(live, "coverage %s  not recorded: %s\n", step, why)
		return
	}
	fmt.Fprintf(live, "coverage %s  recorded in %s\n", step, cover.Path(filepath.Join(c.env.Dir, stateDir), step))
	slices.Sort(w.left)
	for _, l := range w.left {
		fmt.Fprintf(live, "coverage %s  no clean record: %s\n", step, l)
	}
	for _, n := range w.notes {
		fmt.Fprintf(live, "coverage %s  build not recorded: %s\n", step, n)
	}
}

func (c *collector) store(ctx context.Context, w *coverWatch, shards map[string]port.ShardResults) string {
	outcome := map[string]bool{}
	skipped := map[string][]string{}
	tests := map[string][]string{}
	ran := map[string]bool{}
	for _, got := range shards {
		for _, t := range got.Tests {
			ran[t.Name] = true
			tests[t.Package] = append(tests[t.Package], t.Name)
			if _, seen := outcome[t.Package]; !seen {
				outcome[t.Package] = true
			}
			switch t.Result {
			case string(playwright.OutcomePassed):
			case string(playwright.OutcomeSkipped):
				skipped[t.Package] = append(skipped[t.Package], t.Name)
			default:
				outcome[t.Package] = false
			}
		}
	}
	for _, id := range w.units {
		if !ran[id] {
			return "a planned test has no result"
		}
	}
	learned, err := cover.Learn(c.env.Dir, w.raws)
	switch {
	case err != nil:
		return err.Error()
	case learned.Reason != "":
		return learned.Reason
	}
	facts, err := c.env.coverageFacts(ctx, w.step)
	if err != nil {
		return err.Error()
	}
	old, _ := playwright.OpenCoverage(ctx, c.env.Registry.Repo, c.env.Dir, filepath.Join(c.env.Dir, stateDir), w.step.ID, facts, playwright.ServedBuild{})
	whole, err := c.wholeSpecs(ctx, w, tests)
	if err != nil {
		return err.Error()
	}
	var ranFull map[string]bool
	if old != nil {
		ranFull = ranInFull(old.Map.Specs, c.env.Dir, outcome, whole)
	}
	specs := map[string][]string{}
	skips := map[string][]string{}
	loads := map[string][]string{}
	build, loaded := c.buildOf(w, learned)
	for abs, why := range learned.Left {
		w.left = append(w.left, c.relative(abs)+": "+why)
	}
	for abs, ids := range learned.Specs {
		rel := c.relative(abs)
		file, ok := specOutcome(abs, outcome)
		if !ok || !outcome[file] {
			w.left = append(w.left, rel+": a test failed, flaked or did not run")
			continue
		}
		if !whole[file] || strings.HasPrefix(rel, "../") {
			continue
		}
		specs[rel] = ids
		if l := loaded[abs]; len(l) > 0 {
			loads[rel] = l
		}
		if names := skipped[file]; len(names) > 0 {
			slices.Sort(names)
			skips[rel] = names
		}
	}
	head, dirty, ok := c.env.repoState(ctx)
	if !ok || head != w.head || !slices.Equal(dirty, w.dirty) {
		return "the tree changed while the suite ran"
	}
	m := cover.Map{Step: w.step.ID, Commit: head, Dirty: dirty, Facts: facts, Specs: specs, Skips: skips, Build: build, Loads: loads}
	if old != nil {
		m = old.Map.Merge(old.Changed, ranFull, m)
	}
	if len(m.Specs) == 0 {
		return "no spec has a clean coverage record: the collector did not see its pages or its tests did not all pass"
	}
	if err := cover.Write(cover.Path(filepath.Join(c.env.Dir, stateDir), w.step.ID), m); err != nil {
		return err.Error()
	}
	return ""
}

func (c *collector) buildOf(w *coverWatch, learned cover.Learned) (*cover.Build, map[string][]string) {
	if w.served.Dir == "" {
		return nil, nil
	}
	snap, err := cover.ReadBuild(w.served.Path, w.served.Dir)
	why := ""
	switch {
	case err != nil:
		why = err.Error()
	case w.start != "" && w.start != snap.Build.Digest:
		why = "the build directory changed while the suite ran"
	default:
		why = snap.Serves(learned.Served)
	}
	if why != "" {
		w.notes = append(w.notes, why)
		return nil, nil
	}
	loaded := make(map[string][]string, len(learned.Loaded))
	for spec, urls := range learned.Loaded {
		loaded[spec] = snap.Loads(urls)
	}
	return &snap.Build, loaded
}

func (c *collector) wholeSpecs(ctx context.Context, w *coverWatch, tests map[string][]string) (map[string]bool, error) {
	whole := make(map[string]bool, len(tests))
	if !w.narrowed {
		for file := range tests {
			whole[file] = true
		}
		return whole, nil
	}
	t, opts, err := c.env.playwrightTests(w.step)
	if err != nil {
		return nil, err
	}
	listing, err := t.List(ctx, filepath.Join(c.env.Dir, w.step.Dir), opts.Args)
	if err != nil {
		return nil, err
	}
	listed := map[string][]string{}
	for _, test := range listing.Tests {
		listed[test.File] = append(listed[test.File], test.ID)
	}
	return wholeOf(tests, listed), nil
}

func wholeOf(tests, listed map[string][]string) map[string]bool {
	whole := make(map[string]bool, len(tests))
	for file, names := range tests {
		ran := make(map[string]bool, len(names))
		for _, name := range names {
			ran[name] = true
		}
		whole[file] = len(listed[file]) > 0 && !slices.ContainsFunc(listed[file], func(id string) bool { return !ran[id] })
	}
	return whole
}

func ranInFull(recorded map[string][]string, dir string, outcome, whole map[string]bool) map[string]bool {
	out := map[string]bool{}
	for spec := range recorded {
		if file, ok := specOutcome(filepath.Join(dir, filepath.FromSlash(spec)), outcome); ok && whole[file] {
			out[spec] = true
		}
	}
	return out
}

func specOutcome(abs string, outcome map[string]bool) (string, bool) {
	best := ""
	for file := range outcome {
		if file != "" && strings.HasSuffix(filepath.ToSlash(abs), "/"+file) && len(file) > len(best) {
			best = file
		}
	}
	return best, best != ""
}

func (env Env) playwrightTests(step port.Step) (*playwright.Tests, playwrightsplit.Options, error) {
	opts, err := playwrightsplit.ParseOptions(step)
	if err != nil {
		return nil, opts, err
	}
	var runner playwright.Runner = playwright.ExecEnv(env.Environ)
	if sp, ok := env.Registry.Splitters[playwrightsplit.Name].(playwrightsplit.Splitter); ok && sp.Runner != nil {
		runner = sp.Runner
		if e, ok := runner.(interface {
			WithEnv(map[string]string) playwright.Runner
		}); ok && len(step.Env) > 0 {
			runner = e.WithEnv(step.Env)
		}
	}
	t, err := playwright.New(runner)
	return t, opts, err
}

func (env Env) coverageFacts(ctx context.Context, step port.Step) (string, error) {
	t, opts, err := env.playwrightTests(step)
	if err != nil {
		return "", err
	}
	return t.Facts(ctx, filepath.Join(env.Dir, step.Dir), opts.Args, step.Env)
}

func (c *collector) relative(abs string) string {
	rel, err := filepath.Rel(c.env.Dir, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}
