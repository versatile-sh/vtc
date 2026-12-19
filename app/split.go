package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/core/compare"
	"github.com/versatile-sh/vtc/core/shard"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func (env Env) times() fs.Times {
	return fs.Times{Root: filepath.Join(env.Dir, ".vtc", "times")}
}

func (env Env) request(step port.Step, jobs int, only []string, tests map[string][]string, warn io.Writer) (port.SplitRequest, error) {
	recorded, err := env.times().Recorded(step.ID, step.Split.By)
	if errors.Is(err, fs.ErrCorruptTimes) {
		fmt.Fprintf(warn, "vtc: %v; planning %s as if no time were recorded\n", err, step.ID)
		err = nil
	}
	if err != nil {
		return port.SplitRequest{}, err
	}
	req := port.SplitRequest{Step: step, Root: env.Dir, Times: recorded.Units, Fallback: jobs, OneMachine: true, WarmBuild: env.build.warm, Overlap: env.overlap, Debug: env.debug, Only: only, OnlyTests: tests, Overhead: recorded.Overhead}
	if len(only) == 0 && len(tests) == 0 {
		req.Previous = recorded.Layout
	}
	return req, nil
}

const estimateNote = "estimate: planned before its needs ran; vtc run plans it again once they pass"

type validator interface {
	Validate(ctx context.Context, req port.SplitRequest) error
}

type prefetcher interface {
	Prefetch(ctx context.Context, req port.SplitRequest)
}

type listPrefetches struct {
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	wg      sync.WaitGroup
}

func prefetchListings(ctx context.Context, env Env, g port.Gate) *listPrefetches {
	p := &listPrefetches{cancels: map[string]context.CancelFunc{}}
	for _, s := range shard.Steps(g) {
		if len(s.Needs) > 0 || s.Isolate == port.IsolateWorktree {
			continue
		}
		sp, err := env.Registry.splitter(s.Split.By)
		if err != nil {
			continue
		}
		pf, ok := sp.(prefetcher)
		if !ok {
			continue
		}
		sctx, cancel := context.WithCancel(warming(ctx))
		p.cancels[s.ID] = cancel
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			pf.Prefetch(sctx, port.SplitRequest{Step: s, Root: env.Dir})
		}()
	}
	return p
}

func (p *listPrefetches) keep(ids map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, cancel := range p.cancels {
		if !ids[id] {
			cancel()
		}
	}
}

func (p *listPrefetches) stop() {
	p.mu.Lock()
	for _, cancel := range p.cancels {
		cancel()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func validateSplits(ctx context.Context, env Env, g port.Gate) (map[string][]string, error) {
	wholes := map[string][]string{}
	for _, s := range shard.Steps(g) {
		sp, err := env.Registry.splitter(s.Split.By)
		if err != nil {
			return nil, err
		}
		if wholes[s.ID], err = sp.Whole(s); err != nil {
			return nil, err
		}
		if v, ok := sp.(validator); ok {
			if err := v.Validate(ctx, port.SplitRequest{Step: s, Root: env.Dir}); err != nil {
				return nil, err
			}
		}
	}
	return wholes, nil
}

func splitSteps(g port.Gate) map[string]port.Step {
	out := map[string]port.Step{}
	for _, s := range shard.Steps(g) {
		out[s.ID] = s
	}
	return out
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func expandPlans(ctx context.Context, env Env, g port.Gate, jobs int, only map[string][]string, tests map[string]map[string][]string, lenient, warn io.Writer) (port.Gate, []port.SplitSummary, map[string]port.SplitPlan, error) {
	steps := shard.Steps(g)
	if len(steps) == 0 {
		return g, nil, nil, nil
	}
	g = withWebServerLocks(env, g, warn)
	plans := map[string]port.SplitPlan{}
	for _, s := range steps {
		sp, err := env.Registry.splitter(s.Split.By)
		if err != nil {
			return port.Gate{}, nil, nil, err
		}
		whole, err := sp.Whole(s)
		if err != nil {
			return port.Gate{}, nil, nil, err
		}
		req, err := env.request(s, jobs, only[s.ID], tests[s.ID], warn)
		if err != nil {
			return port.Gate{}, nil, nil, err
		}
		p, err := sp.Plan(ctx, req)
		if only, ok := onlyMarked(env, s, whole, p, err, warn); ok {
			p, err = only, nil
		}
		switch {
		case err == nil:
			p.Note = narrowNote(p.Note, req.Only)
			plans[s.ID] = p
		case lenient == nil || errors.Is(err, port.ErrInvalid):
			return port.Gate{}, nil, nil, err
		default:
			fmt.Fprintf(lenient, "split    %s  cannot be planned, so it runs unsplit as one shard: %v\n", s.ID, err)
			plans[s.ID] = port.SplitPlan{Shards: []port.Shard{{Run: whole}}, Note: "planning failed: " + err.Error()}
		}
		if len(s.Needs) > 0 {
			p := plans[s.ID]
			p.Note = appendNote(estimateNote, p.Note)
			plans[s.ID] = p
		}
	}
	expanded, summaries, err := shard.Expand(g, plans)
	return expanded, summaries, plans, err
}

func narrowNote(note string, only []string) string {
	if len(only) == 0 {
		return note
	}
	return appendNote(fmt.Sprintf("narrowed to %s by the selection or --filter", plural(len(only), "unit")), note)
}

func appendNote(a, b string) string {
	if b == "" {
		return a
	}
	return a + "; " + b
}

func liveOut(asJSON bool, stdout, stderr io.Writer) io.Writer {
	if asJSON {
		return stderr
	}
	return stdout
}

func wholeGate(ctx context.Context, env Env, g port.Gate) (port.Gate, error) {
	wholes, err := validateSplits(ctx, env, g)
	if err != nil {
		return port.Gate{}, err
	}
	return shard.Whole(g, wholes), nil
}

type collector struct {
	env    Env
	mu     sync.Mutex
	times  map[string]map[string]time.Duration
	owner  map[string]string
	extra  map[string][]time.Duration
	layout map[string][][]string
	cover  map[string]*coverWatch
}

func newCollector(env Env) *collector {
	return &collector{env: env, times: map[string]map[string]time.Duration{}, owner: map[string]string{}, extra: map[string][]time.Duration{},
		layout: map[string][][]string{}, cover: map[string]*coverWatch{}}
}

func (c *collector) planned(step string, req port.SplitRequest, p port.SplitPlan) {
	if len(req.Only) > 0 || len(req.OnlyTests) > 0 || len(p.Layout) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.layout[step] = p.Layout
}

func (c *collector) overhead(step string, run schema.StepRun, got port.ShardResults) {
	if run.ReusedFrom != "" || len(got.Packages) == 0 {
		return
	}
	var spent time.Duration
	for _, p := range got.Packages {
		d, ok := got.Times[p.Name]
		if !ok || p.Cached {
			return
		}
		spent += d
	}
	per := max(time.Duration(run.WallMS)*time.Millisecond-spent, 0) / time.Duration(len(got.Packages))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.extra[step] = append(c.extra[step], per)
}

func (c *collector) collect(step port.Step, results, logPath string) (port.ShardResults, bool) {
	sp, ok := c.env.Registry.Splitters[step.Splitter]
	if !ok {
		return port.ShardResults{}, false
	}
	c.raw(step, results)
	f, err := os.Open(results)
	if err != nil {
		return port.ShardResults{}, false
	}
	defer f.Close()
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return port.ShardResults{}, false
	}
	defer log.Close()
	fmt.Fprintf(log, "vtc: the test output below is the text of %s\n", filepath.Base(results))
	got, err := sp.Read(f, log)
	if err != nil {
		fmt.Fprintf(log, "vtc: %v\n", err)
		return port.ShardResults{}, false
	}
	if step.Splitter == gotestsplit.Name {
		got.Way = gotestsplit.ReadWay(results)
		_ = os.Remove(results + gotestsplit.WaySuffix)
	}
	return got, true
}

func (c *collector) record(step port.Step, got port.ShardResults) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.times[step.SplitOf] == nil {
		c.times[step.SplitOf] = map[string]time.Duration{}
	}
	c.owner[step.SplitOf] = step.Splitter
	for k, d := range got.Times {
		c.times[step.SplitOf][k] += d
	}
}

func (c *collector) save(ctx context.Context, live io.Writer, shown func(string) string) {
	ids := make([]string, 0, len(c.times))
	for id := range c.times {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		path, err := c.env.times().Merge(id, c.owner[id], c.times[id], c.layout[id], c.extra[id]...)
		if err != nil {
			fmt.Fprintf(live, "vtc: record times of %s: %v\n", id, err)
			continue
		}
		trace.File(ctx, "write", path)
		trace.File(ctx, "write", path)
		fmt.Fprintf(live, "times    %s  %d units recorded in %s\n", id, len(c.times[id]), shown(path))
	}
}

func resultsOf(r schema.Report, dir port.RunDir, reg Registry) (map[string]compare.Group, error) {
	out := map[string]compare.Group{}
	for _, s := range r.Steps {
		if s.Splitter == "" || s.Status == schema.StatusUnaffected {
			continue
		}
		key := s.SplitOf
		if key == "" {
			key = s.ID
		}
		g := out[key]
		tests, err := readResults(reg, s, dir)
		switch {
		case errors.Is(err, os.ErrNotExist):
			g.Missing = append(g.Missing, s.ID)
		case err != nil:
			return nil, err
		default:
			g.Tests = append(g.Tests, tests.Tests...)
			g.Packages = append(g.Packages, tests.Packages...)
		}
		out[key] = g
	}
	return out, nil
}

func readResults(reg Registry, s schema.StepRun, dir port.RunDir) (port.ShardResults, error) {
	sp, err := reg.splitter(s.Splitter)
	if err != nil {
		return port.ShardResults{}, err
	}
	if s.Results == "" {
		return port.ShardResults{}, os.ErrNotExist
	}
	f, err := os.Open(filepath.Join(dir.Path, s.Results))
	if err != nil {
		return port.ShardResults{}, err
	}
	defer f.Close()
	got, err := sp.Read(f, nil)
	if err != nil {
		return port.ShardResults{}, fmt.Errorf("%s of run %s: %w", s.Results, dir.Name, err)
	}
	return got, nil
}

func verifyCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("verify")
	fs := flagSet(c)
	jobsText := defaultConcurrency(env.CPUs)
	fs.StringVar(&jobsText, "concurrency", jobsText, "")
	fs.StringVar(&jobsText, "jobs", jobsText, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	prove := fs.String("prove", "", "")
	asJSON := fs.Bool("json", false, "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("verify takes no arguments (see vtc verify --help)")
	}
	if *prove != "" {
		return fmt.Errorf("verify --prove %s is not implemented yet, so a wrapper command keeps running unsplit in every parallel run", *prove)
	}
	jobs, err := concurrency(jobsText, env.CPUs)
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, *name)
	if err != nil {
		return err
	}
	steps := shard.Steps(g)
	if *asJSON {
		return verifyJSON(ctx, env, g.Name, steps, jobs, stdout)
	}
	if len(steps) == 0 {
		fmt.Fprintf(stdout, "gate %s has no split step; nothing to verify\n", g.Name)
		return nil
	}
	failed := 0
	for _, s := range steps {
		if _, err := verifyStep(ctx, env, s, jobs, stdout); err != nil {
			failed++
			fmt.Fprintf(stdout, "FAIL  %s: %v\n", s.ID, err)
		}
	}
	if failed > 0 {
		fmt.Fprintf(stdout, "FAIL: %d of %d split steps would drop or double work\n", failed, len(steps))
		return errFailed
	}
	fmt.Fprintf(stdout, "OK: every split step runs each unit exactly once\n")
	return nil
}

func verifyStep(ctx context.Context, env Env, s port.Step, jobs int, stdout io.Writer) (int, error) {
	sp, err := env.Registry.splitter(s.Split.By)
	if err != nil {
		return 0, err
	}
	if _, err := sp.Whole(s); err != nil {
		return 0, err
	}
	req, err := env.request(s, jobs, nil, nil, stdout)
	if err != nil {
		return 0, err
	}
	p, err := sp.Verify(ctx, req)
	if err != nil {
		return 0, err
	}
	fmt.Fprintf(stdout, "ok    %s: %s by %s cover every unit exactly once\n", s.ID, plural(len(p.Shards), "shard"), s.Split.By)
	if len(s.Needs) > 0 {
		fmt.Fprintf(stdout, "      %s: %s\n", s.ID, estimateNote)
	}
	return len(p.Shards), nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func usesIsolation(g port.Gate) bool {
	return slices.ContainsFunc(g.Steps, func(s port.Step) bool { return s.Isolate != "" })
}

func checkIsolation(ctx context.Context, env Env, g port.Gate, allowDirty bool) error {
	if !usesIsolation(g) {
		return nil
	}
	var ids []string
	for _, s := range g.Steps {
		if s.Isolate != "" {
			ids = append(ids, s.ID)
		}
	}
	git, ok := env.Registry.Repo.Head(ctx, env.Dir)
	if !ok || git.Head == "" {
		return fmt.Errorf("isolate: worktree on %s needs a git repository with a commit, and %s is not one (fix: git init and commit, or remove isolate)", strings.Join(ids, ", "), env.Dir)
	}
	if git.Dirty && !allowDirty {
		return fmt.Errorf("isolate: worktree on %s checks out HEAD, but the tree has uncommitted changes those steps would not see (fix: commit or stash them, or pass --allow-dirty to run HEAD anyway)", strings.Join(ids, ", "))
	}
	return nil
}
