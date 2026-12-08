package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/core/cache"
	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/fingerprint"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/gotest"
	"github.com/versatile-sh/shinsoku/store/fs"
	"github.com/versatile-sh/shinsoku/tmpslot"
)

const gotestName = "gotest"

var goTools = []string{
	"go version",
	"go env GOVERSION GOOS GOARCH GOAMD64 GOARM GOARM64 GO386 GOEXPERIMENT GOFIPS140 CGO_ENABLED CC CXX CGO_CFLAGS CGO_CPPFLAGS CGO_CXXFLAGS CGO_LDFLAGS GOFLAGS GOTOOLCHAIN GOWORK GOMOD GO111MODULE GODEBUG",
}

const logTail = 20

type cacheSpec struct {
	full port.Gate
	cfg  port.CacheConfig
	mode cache.Mode
}

func newCacheSpec(g port.Gate, o runOptions) *cacheSpec {
	if g.Cache == nil || o.noCache {
		return nil
	}
	return &cacheSpec{full: g, cfg: *g.Cache, mode: cache.Mode{Read: !o.force && !o.serial, Agreements: g.Cache.Agreements}}
}

func (env Env) cacheStore(cfg port.CacheConfig) (port.Cache, error) {
	name := cfg.Store
	if name == "" {
		name = "fs"
	}
	open, ok := env.Registry.Caches[name]
	if !ok {
		return nil, badUsage(fmt.Sprintf("unknown cache store %q, known: %s", name, strings.Join(slices.Sorted(maps.Keys(env.Registry.Caches)), ", ")))
	}
	return open(filepath.Join(env.cache(), "shinsoku", "results", projectKey(env.Dir))), nil
}

func (env Env) cacheLedger() fs.CacheLedger {
	return fs.CacheLedger{Path: filepath.Join(env.Dir, stateDir, "cache", "ledger.jsonl")}
}

type keyer struct {
	env     Env
	spec    *cacheSpec
	dirty   bool
	mu      sync.Mutex
	tracked map[string]bool
	tools   map[string]cache.Tool
	lists   map[string]gotest.Closure
}

func (k *keyer) original(id string) port.Step {
	for _, s := range k.spec.full.Steps {
		if s.ID == id {
			return s
		}
	}
	return port.Step{ID: id}
}

func usesGotest(s port.Step) bool {
	return (s.Split != nil && s.Split.By == gotestName) || (s.Select != nil && s.Select.By == gotestName)
}

func gotestOptions(s port.Step) ([]string, string) {
	patterns := []string{"./..."}
	if s.Split != nil && s.Split.By == gotestName {
		if p := s.Split.Options["packages"]; len(p) > 0 {
			patterns = p
		}
		return patterns, strings.Join(s.Split.Options["flags"], " ")
	}
	if p := s.Select.Options["packages"]; len(p) > 0 {
		patterns = p
	}
	return patterns, strings.Join(s.Select.Options["flags"], " ")
}

func sourced(s port.Step) bool {
	return len(s.Inputs) > 0 || usesGotest(s)
}

func (k *keyer) alwaysGlobs() []string {
	out := slices.DeleteFunc(slices.Clone(affect.DefaultAlways), func(g string) bool { return g == "shinsoku.yml" || g == "shinsoku.json" })
	return append(out, k.spec.full.Always...)
}

func (k *keyer) ingredients(ctx context.Context, def port.Step, command, units []string, needs []cache.Need) (cache.Ingredients, error) {
	in := cache.Ingredients{Definition: fingerprint.Definition(def), Command: command, Dir: def.Dir, Env: def.Env, Isolate: def.Isolate, Needs: needs, Units: units}
	if in.Definition == "" {
		return in, errors.New("its definition cannot be encoded")
	}
	tree := fingerprint.Tree{Root: k.env.Dir}
	if def.Isolate == port.IsolateWorktree {
		if k.dirty {
			return in, errors.New("isolate: worktree runs HEAD, and the tree has uncommitted changes the key would hash")
		}
		tracked, err := k.trackedFiles(ctx)
		if err != nil {
			return in, err
		}
		tree.Tracked = tracked
	}
	var err error
	if in.Inputs, err = tree.Files(def.Inputs); err != nil {
		return in, fmt.Errorf("inputs: %w", err)
	}
	if in.Always, err = tree.Files(k.alwaysGlobs()); err != nil {
		return in, fmt.Errorf("always: %w", err)
	}
	tools := slices.Clone(k.spec.full.Tools)
	if usesGotest(def) {
		tools = append(tools, goTools...)
		patterns, flags := gotestOptions(def)
		c, err := k.closure(ctx, def, patterns, flags)
		if err != nil {
			return in, err
		}
		files, modules, err := tree.Go(def.Dir, c.For(units))
		if err != nil {
			return in, fmt.Errorf("go files: %w", err)
		}
		in.Inputs, in.Modules = append(in.Inputs, files...), modules
	}
	for _, t := range tools {
		tool, err := k.tool(ctx, def, t)
		if err != nil {
			return in, err
		}
		in.Tools = append(in.Tools, tool)
	}
	in.Inherited = fingerprint.Inherited(k.env.Environ, def.Env, k.spec.cfg.IgnoreEnv)
	return in, nil
}

func (k *keyer) runner(env map[string]string) gotest.Runner {
	r := k.env.Registry.Commands
	if e, ok := r.(envRunner); ok && len(env) > 0 {
		return e.WithEnv(env)
	}
	return r
}

type envRunner interface {
	WithEnv(env map[string]string) gotest.Runner
}

func (k *keyer) closure(ctx context.Context, def port.Step, patterns []string, flags string) (gotest.Closure, error) {
	id := strings.Join([]string{def.Dir, fingerprint.Definition(port.Step{Env: def.Env}), flags, strings.Join(patterns, "\x00")}, "\x01")
	k.mu.Lock()
	c, ok := k.lists[id]
	k.mu.Unlock()
	if ok {
		return c, nil
	}
	g, err := gotest.New(gotest.WithBuildFlags(k.runner(def.Env), gotest.BuildFlags(flags)))
	if err != nil {
		return gotest.Closure{}, err
	}
	c, err = g.Closure(ctx, filepath.Join(k.env.Dir, def.Dir), patterns)
	if err != nil {
		return gotest.Closure{}, err
	}
	k.mu.Lock()
	k.lists[id] = c
	k.mu.Unlock()
	return c, nil
}

func (k *keyer) tool(ctx context.Context, def port.Step, command string) (cache.Tool, error) {
	id := strings.Join([]string{command, def.Dir, fingerprint.Definition(port.Step{Env: def.Env})}, "\x01")
	k.mu.Lock()
	t, ok := k.tools[id]
	k.mu.Unlock()
	if ok {
		return t, nil
	}
	out, err := k.runner(def.Env).Run(ctx, filepath.Join(k.env.Dir, def.Dir), "sh", "-c", command)
	if err != nil {
		return cache.Tool{}, fmt.Errorf("tool %q: %w", command, err)
	}
	t = cache.Tool{Command: command, Digest: cache.Digest(out)}
	k.mu.Lock()
	k.tools[id] = t
	k.mu.Unlock()
	return t, nil
}

func (k *keyer) trackedFiles(ctx context.Context) (map[string]bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tracked != nil {
		return k.tracked, nil
	}
	out, err := k.env.Registry.Commands.Run(ctx, k.env.Dir, "git", "ls-files", "-z")
	if err != nil {
		return nil, fmt.Errorf("list the files of HEAD: %w", err)
	}
	k.tracked = map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			k.tracked[p] = true
		}
	}
	return k.tracked, nil
}

type prepared struct {
	keyed     map[string]cache.Keyed
	ingr      map[string]cache.Ingredients
	entries   map[string]port.CacheEntry
	decisions map[string]schema.CacheStep
	order     []schema.CacheStep
	defs      map[string]string
	streaks   map[string]int
}

func prepare(ctx context.Context, k *keyer, store port.Cache, run port.Gate, serial bool, warn io.Writer) (prepared, error) {
	p := prepared{keyed: map[string]cache.Keyed{}, ingr: map[string]cache.Ingredients{}, entries: map[string]port.CacheEntry{}, decisions: map[string]schema.CacheStep{}, defs: map[string]string{}}
	checks, err := k.env.cacheLedger().Load()
	if err != nil {
		return p, err
	}
	for _, s := range k.spec.full.Steps {
		p.defs[s.ID] = fingerprint.Definition(s)
	}
	p.streaks = cache.Streaks(checks, k.spec.full.Name, p.defs)
	var order []port.Step
	for _, w := range plan.Waves(run) {
		order = append(order, w.Steps...)
	}
	for _, s := range order {
		def := k.original(s.ID)
		kd := cache.Keyed{Streak: p.streaks[s.ID], Undeclared: len(def.Inputs) == 0, Reason: cache.Uncacheable(k.spec.full, def, sourced(def), p.keyed)}
		if kd.Reason == "" {
			in, err := k.ingredients(ctx, def, s.Run, nil, needKeys(def, p.keyed))
			switch {
			case err != nil:
				kd.Reason = "cannot be hashed: " + err.Error()
			default:
				kd.Key = cache.Key(in)
				p.ingr[s.ID] = in
			}
		}
		if kd.Key != "" && s.Split != nil && !serial {
			kd.Deferred = true
		}
		if kd.Key != "" && !kd.Deferred && k.spec.mode.Read {
			e, hit, err := store.Get(kd.Key)
			if err != nil {
				fmt.Fprintf(warn, "cache    %s  the entry cannot be read, so it is a miss: %v\n", s.ID, err)
				_, _ = store.Delete(kd.Key)
			}
			if hit {
				kd.Hit, kd.EntryTree, p.entries[s.ID] = true, e.Tree, e
			}
		}
		p.keyed[s.ID] = kd
	}
	p.order = cache.Decide(run, p.keyed, k.spec.mode)
	for _, d := range p.order {
		p.decisions[d.ID] = d
	}
	return p, nil
}

func needKeys(def port.Step, keyed map[string]cache.Keyed) []cache.Need {
	out := make([]cache.Need, 0, len(def.Needs))
	for _, n := range def.Needs {
		out = append(out, cache.Need{ID: n, Key: keyed[n].Key})
	}
	return out
}

type part struct {
	logical  string
	key      string
	decision string
	reason   string
	entry    port.CacheEntry
	hit      bool
	streak   int
	start    time.Time
	noStore  string
	verdict  string
	served   bool
	stored   bool
	describe []string
}

type resultCache struct {
	env    Env
	spec   *cacheSpec
	store  port.Cache
	keyer  *keyer
	pre    prepared
	start  *schema.Git
	run    string
	live   io.Writer
	mu     sync.Mutex
	units  map[string][]string
	parts  map[string]*part
	puts   map[string]port.CacheEntry
	checks []schema.CacheCheck
}

func openCache(ctx context.Context, env Env, spec *cacheSpec, run port.Gate, report schema.Report, serial bool, live io.Writer) (*resultCache, error) {
	git := report.Git
	store, err := env.cacheStore(spec.cfg)
	if err != nil {
		return nil, err
	}
	if git != nil {
		spec.mode.Tree = git.Tree
	}
	k := &keyer{env: env, spec: spec, dirty: git != nil && git.Dirty, tools: map[string]cache.Tool{}, lists: map[string]gotest.Closure{}}
	pre, err := prepare(ctx, k, store, run, serial, live)
	if err != nil {
		return nil, err
	}
	rc := &resultCache{env: env, spec: spec, store: store, keyer: k, pre: pre, start: git, run: report.Name, live: live, units: map[string][]string{}, parts: map[string]*part{}, puts: map[string]port.CacheEntry{}}
	mode := "write-only: passing results are stored, none is used (--force or --serial)"
	if spec.mode.Read {
		mode = fmt.Sprintf("read-write: a hit is used after %d agreements in a row with real runs", spec.mode.Agreements)
	}
	fmt.Fprintf(live, "cache: %s\n", mode)
	for _, d := range pre.order {
		fmt.Fprintf(live, "cache    %-11s %s  %s\n", d.Decision, d.ID, d.Reason)
	}
	return rc, nil
}

func (rc *resultCache) shards(step port.Step, shards []port.Step, p port.SplitPlan) {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	for i, sh := range shards {
		if i < len(p.Shards) {
			rc.units[sh.ID] = slices.Clone(p.Shards[i].Units)
		}
	}
}

func (rc *resultCache) decide(ctx context.Context, step port.Step) *part {
	logicalID := logical(step.ID, step.SplitOf)
	kd := rc.pre.keyed[logicalID]
	pt := &part{logical: logicalID, streak: kd.Streak, start: rc.env.Now()}
	def := rc.keyer.original(logicalID)
	shard := step.SplitOf != "" && step.SplitOf != step.ID
	switch {
	case kd.Key == "":
		pt.decision, pt.reason = schema.CacheUncacheable, kd.Reason
		return pt
	case shard:
		rc.mu.Lock()
		units := rc.units[step.ID]
		rc.mu.Unlock()
		if len(units) == 0 {
			pt.decision, pt.reason = schema.CacheUncacheable, "this shard lists its units when it starts, so no key can name them"
			return pt
		}
		in, err := rc.keyer.ingredients(ctx, def, step.Run, units, needKeys(def, rc.pre.keyed))
		if err != nil {
			pt.decision, pt.reason = schema.CacheUncacheable, "cannot be hashed: "+err.Error()
			return pt
		}
		pt.key, pt.describe = cache.Key(in), cache.Describe(in)
		if rc.spec.mode.Read {
			rc.lookup(step.ID, pt)
		}
		pt.decision, pt.reason = cache.Use(cache.Keyed{Hit: pt.hit, EntryTree: pt.entry.Tree, Streak: pt.streak, Undeclared: len(def.Inputs) == 0}, rc.spec.mode)
		return pt
	}
	d := rc.pre.decisions[logicalID]
	pt.key, pt.decision, pt.reason, pt.describe = kd.Key, d.Decision, d.Reason, cache.Describe(rc.pre.ingr[logicalID])
	if e, ok := rc.pre.entries[logicalID]; ok {
		pt.entry, pt.hit = e, true
	}
	if len(def.Needs) > 0 {
		in, err := rc.keyer.ingredients(ctx, def, step.Run, nil, needKeys(def, rc.pre.keyed))
		if err != nil || cache.Key(in) != kd.Key {
			pt.noStore = "its inputs changed after the run planned its key (a need wrote them), so its result is not stored"
			if pt.decision == schema.CacheServed {
				pt.decision, pt.reason = schema.CacheShadow, "the hit is not used: "+pt.noStore
			}
		}
	}
	return pt
}

func (rc *resultCache) lookup(id string, pt *part) {
	e, hit, err := rc.store.Get(pt.key)
	if err != nil {
		fmt.Fprintf(rc.live, "cache    %s  the entry cannot be read, so it is a miss: %v\n", id, err)
		_, _ = rc.store.Delete(pt.key)
		return
	}
	pt.entry, pt.hit = e, hit
}

func (rc *resultCache) check(pt *part, part, verdict, reason string) {
	c := schema.CacheCheck{
		Schema: schema.CacheLedgerSchema, Time: rc.env.Now().UTC(), Gate: rc.spec.full.Name, Run: rc.run, Step: pt.logical, Part: part,
		Def: rc.pre.defs[pt.logical], Key: pt.key, Verdict: verdict, Reason: reason,
	}
	if pt.hit {
		c.Origin, c.OriginTree = pt.entry.Run, pt.entry.Tree
	}
	if rc.start != nil {
		c.Commit, c.Tree = rc.start.Head, rc.start.Tree
	}
	rc.mu.Lock()
	rc.checks = append(rc.checks, c)
	rc.mu.Unlock()
}

func (r *stepRunner) fromCache(ctx context.Context, step port.Step, inv port.Invocation) (port.Outcome, bool) {
	rc := r.cache
	if rc == nil {
		return port.Outcome{}, false
	}
	pt := rc.decide(ctx, step)
	rc.mu.Lock()
	rc.parts[step.ID] = pt
	rc.mu.Unlock()
	if pt.decision != schema.CacheServed {
		return port.Outcome{}, false
	}
	var got port.ShardResults
	if inv.Results != "" {
		sp, ok := r.env.Registry.Splitters[step.Splitter]
		var err error
		if ok {
			got, err = sp.Read(bytes.NewReader(pt.entry.Results), nil)
		}
		if !ok || err != nil || len(pt.entry.Results) == 0 {
			pt.decision, pt.reason = schema.CacheShadow, "the hit is not used: its test results cannot be restored"
			return port.Outcome{}, false
		}
		if err := os.WriteFile(inv.Results, pt.entry.Results, 0o600); err != nil {
			pt.decision, pt.reason = schema.CacheShadow, "the hit is not used: "+err.Error()
			return port.Outcome{}, false
		}
	}
	text := fmt.Sprintf("shinsoku: served from the cache: key %s, run %s, commit %s; nothing ran\n", pt.key, pt.entry.Run, pt.entry.Commit)
	if len(pt.entry.LogTail) > 0 {
		text += "shinsoku: the end of that run's log:\n" + strings.Join(pt.entry.LogTail, "\n") + "\n"
	}
	if err := os.WriteFile(inv.Log, []byte(text), 0o600); err != nil {
		pt.decision, pt.reason = schema.CacheShadow, "the hit is not used: "+err.Error()
		return port.Outcome{}, false
	}
	if inv.Results != "" {
		r.keepResults(step, got, false)
	}
	pt.served = true
	rc.check(pt, step.ID, schema.CacheServed, "")
	return port.Outcome{Status: schema.StatusPassed, ExitCode: pt.entry.ExitCode}, true
}

func (r *stepRunner) toCache(ctx context.Context, step port.Step, inv port.Invocation, out port.Outcome) {
	rc := r.cache
	if rc == nil {
		return
	}
	rc.mu.Lock()
	pt := rc.parts[step.ID]
	rc.mu.Unlock()
	if pt == nil || pt.key == "" {
		return
	}
	real, results := r.realOf(step, inv.Results, out)
	switch {
	case pt.hit && (pt.decision == schema.CacheShadow || pt.decision == schema.CacheProducer):
		verdict, reason, differ := cache.Check(pt.entry, real)
		if verdict == schema.VerdictMiss {
			again := r.rerun(ctx, step)
			second, _, _ := cache.Check(pt.entry, again)
			verdict, reason = cache.Confirm(verdict, reason, second)
		}
		pt.verdict = verdict
		rc.check(pt, step.ID, verdict, reason)
		if verdict == schema.VerdictMiss || (verdict == schema.VerdictUnproven && real.Status == schema.StatusFailed) {
			_, _ = rc.store.Delete(pt.key)
		}
		if verdict == schema.VerdictMiss {
			rc.printMiss(step.ID, pt, reason, differ)
		}
	case rc.spec.mode.Read && !pt.hit:
		rc.check(pt, step.ID, schema.CacheAbsent, "")
	}
	if out.Status == schema.StatusFailed || out.Status == schema.StatusTimedOut {
		_, _ = rc.store.Delete(pt.key)
		return
	}
	if out.Status != schema.StatusPassed || pt.noStore != "" || (inv.Results != "" && results == nil) {
		return
	}
	tail, _ := fs.Tail(inv.Log, logTail)
	e := port.CacheEntry{
		Key: pt.key, Step: pt.logical, Part: step.ID, Status: out.Status, ExitCode: out.ExitCode, WallMS: rc.env.Now().Sub(pt.start).Milliseconds(),
		Run: r.dir.Name, RunDir: r.dir.Path, Time: rc.env.Now().UTC(), Splitter: step.Splitter, Tests: real.Tests, Packages: real.Packages,
		Results: results, LogTail: tail,
	}
	if rc.start != nil {
		e.Commit, e.Tree = rc.start.Head, rc.start.Tree
	}
	rc.mu.Lock()
	rc.puts[step.ID] = e
	rc.mu.Unlock()
}

func (r *stepRunner) realOf(step port.Step, results string, out port.Outcome) (cache.Real, []byte) {
	real := cache.Real{Status: out.Status, ExitCode: out.ExitCode}
	if results == "" {
		return real, nil
	}
	data, err := os.ReadFile(results)
	if err != nil {
		return real, nil
	}
	sp, ok := r.env.Registry.Splitters[step.Splitter]
	if !ok {
		return real, nil
	}
	got, err := sp.Read(bytes.NewReader(data), nil)
	if err != nil {
		return real, nil
	}
	real.Tests, real.Packages = got.Tests, got.Packages
	return real, data
}

func (r *stepRunner) rerun(ctx context.Context, step port.Step) cache.Real {
	id := step.ID + ".confirm"
	inv := port.Invocation{Step: step, Dir: filepath.Join(r.env.Dir, step.Dir), Log: r.log(id)}
	if step.Splitter != "" {
		inv.Results = r.results(id)
	}
	r.note(inv.Log, "the cache entry disagreed with the real run, so the step runs once more to confirm it")
	tmp, err := r.takeTmp(step, id)
	if err != nil {
		r.note(inv.Log, fmt.Sprintf("create TMPDIR: %v", err))
		return cache.Real{Status: schema.StatusCancelled}
	}
	defer tmp.release()
	inv.TmpDir, inv.Hold = tmp.path, tmp.hold()
	if step.Isolate == port.IsolateWorktree {
		tree, err := r.addTree(ctx, id)
		if err != nil {
			return cache.Real{Status: schema.StatusCancelled}
		}
		defer func() { _ = r.removeTree(context.WithoutCancel(ctx), tree) }()
		inv.Dir = filepath.Join(tree, step.Dir)
	}
	out := r.executor.Execute(ctx, inv)
	_ = tmpslot.RemoveAll(inv.TmpDir)
	real, _ := r.realOf(step, inv.Results, out)
	return real
}

func (rc *resultCache) printMiss(id string, pt *part, reason string, differ []string) {
	var b strings.Builder
	fmt.Fprintf(&b, "MISS     %s  the cache entry from run %s (commit %s) said passed: %s; the entry is deleted and the streak reset\n", id, pt.entry.Run, pt.entry.Commit, reason)
	if len(differ) > 0 {
		fmt.Fprintf(&b, "         differs: %s\n", strings.Join(differ, "; "))
	}
	for _, line := range pt.describe {
		fmt.Fprintf(&b, "         key %s\n", line)
	}
	_, _ = io.WriteString(rc.live, b.String())
}

func (rc *resultCache) commit(ctx context.Context, report *schema.Report) error {
	if rc == nil {
		return nil
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	report.Cache = &schema.RunCache{Mode: schema.CacheWrite, Agreements: rc.spec.mode.Agreements}
	if rc.spec.mode.Read {
		report.Cache.Mode = schema.CacheReadWrite
	}
	now, ok := rc.env.Registry.Repo.Head(ctx, rc.env.Dir)
	switch {
	case rc.start == nil || rc.start.Tree == "" || !ok || now.Tree == "":
		report.Cache.NotStored = "the run has no git tree hash, so nothing proves what it ran on"
	case now.Tree != rc.start.Tree || now.Head != rc.start.Head:
		report.Cache.NotStored = fmt.Sprintf("the tree changed while the run ran (tree %s, then %s): a step wrote a file that is not ignored", short(rc.start.Tree), short(now.Tree))
	}
	checks := rc.checks
	if report.Cache.NotStored != "" {
		checks = slices.DeleteFunc(slices.Clone(checks), func(c schema.CacheCheck) bool { return c.Verdict == schema.VerdictAgree })
	}
	if report.Cache.NotStored == "" && report.Status != schema.StatusCancelled {
		for _, id := range slices.Sorted(maps.Keys(rc.puts)) {
			e := rc.puts[id]
			if err := rc.store.Put(e.Key, e); err != nil {
				fmt.Fprintf(rc.live, "cache    %s  not stored: %v\n", id, err)
				continue
			}
			report.Cache.Stored++
			if pt := rc.parts[id]; pt != nil {
				pt.stored = true
			}
		}
	}
	if report.Cache.NotStored != "" {
		fmt.Fprintf(rc.live, "cache: nothing stored: %s\n", report.Cache.NotStored)
	}
	if len(checks) == 0 {
		return nil
	}
	return rc.env.cacheLedger().Append(checks)
}

func (rc *resultCache) finish(steps []schema.StepRun) {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	for i := range steps {
		pt := rc.parts[steps[i].ID]
		if pt == nil {
			continue
		}
		sc := &schema.StepCache{Key: pt.key, Decision: pt.decision, Reason: pt.reason, Streak: pt.streak, Verdict: pt.verdict, Stored: pt.stored}
		if pt.hit {
			sc.From, sc.Commit = pt.entry.Run, pt.entry.Commit
		}
		steps[i].Cache = sc
		if pt.served && steps[i].Status == schema.StatusPassed {
			steps[i].Status = schema.StatusCached
			steps[i].Reason = fmt.Sprintf("served from the cache: run %s, commit %s", pt.entry.Run, pt.entry.Commit)
		}
	}
}

func cachedStatus(status schema.Status, steps []schema.StepRun) schema.Status {
	if status != schema.StatusPassed {
		return status
	}
	cached := 0
	for _, s := range steps {
		switch s.Status {
		case schema.StatusCached:
			cached++
		case schema.StatusUnaffected:
		default:
			return status
		}
	}
	if cached == 0 {
		return status
	}
	return schema.StatusCached
}

func runCounts(steps []schema.StepRun) (ran, cached, unaffected int) {
	for _, s := range steps {
		switch s.Status {
		case schema.StatusCached:
			cached++
		case schema.StatusUnaffected:
			unaffected++
		default:
			ran++
		}
	}
	return ran, cached, unaffected
}

func countsText(steps []schema.StepRun) string {
	ran, cached, unaffected := runCounts(steps)
	switch {
	case cached > 0:
		return fmt.Sprintf(" (%d ran, %d cached, %d unaffected)", ran, cached, unaffected)
	case unaffected > 0:
		return fmt.Sprintf(" (%d ran, %d unaffected)", ran, unaffected)
	}
	return ""
}

type cacheObserver struct {
	inner interface {
		Started(s port.Step)
		Finished(r schema.StepRun)
	}
	rc *resultCache
	w  io.Writer
}

func (o cacheObserver) Started(s port.Step) {
	o.inner.Started(s)
}

func (o cacheObserver) Finished(r schema.StepRun) {
	if o.rc != nil {
		o.rc.mu.Lock()
		pt := o.rc.parts[r.ID]
		o.rc.mu.Unlock()
		if pt != nil && pt.served && r.Status == schema.StatusPassed {
			fmt.Fprintf(o.w, "cached   %s  from run %s, commit %s\n", r.ID, pt.entry.Run, pt.entry.Commit)
			return
		}
	}
	o.inner.Finished(r)
}

func forCompare(r schema.Report) (schema.Report, []string) {
	var cached []string
	r.Steps = slices.Clone(r.Steps)
	for i, s := range r.Steps {
		if s.Status == schema.StatusCached {
			cached = append(cached, s.ID)
			r.Steps[i].Status = schema.StatusPassed
		}
	}
	if r.Status == schema.StatusCached {
		r.Status = schema.StatusPassed
	}
	if len(cached) == 0 {
		return r, nil
	}
	return r, []string{fmt.Sprintf("run %s served %s from the cache, compared as the passed results they restore: %s", r.Name, plural(len(cached), "step"), strings.Join(cached, ", "))}
}

func planCache(ctx context.Context, env Env, spec *cacheSpec, run port.Gate, serial bool, warn io.Writer) (*schema.CachePlan, error) {
	store, err := env.cacheStore(spec.cfg)
	if err != nil {
		return nil, err
	}
	k := &keyer{env: env, spec: spec, tools: map[string]cache.Tool{}, lists: map[string]gotest.Closure{}}
	if git, ok := env.Registry.Repo.Head(ctx, env.Dir); ok {
		k.dirty, spec.mode.Tree = git.Dirty, git.Tree
	}
	pre, err := prepare(ctx, k, store, run, serial, warn)
	if err != nil {
		return nil, err
	}
	mode := schema.CacheWrite
	if spec.mode.Read {
		mode = schema.CacheReadWrite
	}
	return &schema.CachePlan{Mode: mode, Agreements: spec.mode.Agreements, Steps: pre.order}, nil
}
