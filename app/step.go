package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/core/sched"
	"github.com/versatile-sh/vtc/core/shard"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/tmpslot"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const exitNotFound = 127

const scriptLimit = 32 << 10

type prefixer interface {
	Prefix(ctx context.Context, dir string) (string, error)
}

type splitGroup struct {
	req      port.SplitRequest
	tree     string
	fallback bool
	results  map[string]port.ShardResults
	timeout  time.Duration
	budget   budget
	merge    port.Merge
}

type budget struct {
	running int
	spent   time.Duration
	since   time.Time
}

func (b *budget) start(now time.Time, timeout time.Duration) time.Time {
	if b.running == 0 {
		b.since = now
	}
	b.running++
	return b.since.Add(timeout - b.spent)
}

func (b *budget) stop(now time.Time) {
	b.running--
	if b.running == 0 {
		b.spent += now.Sub(b.since)
	}
}

var errGroupTimeout = errors.New("the timeout of the split step expired")

type stepRunner struct {
	env       Env
	executor  port.Executor
	dir       port.RunDir
	gate      string
	collect   *collector
	jobs      int
	keepTmp   bool
	live      io.Writer
	gitMu     sync.Mutex
	mu        sync.Mutex
	worktrees map[string]string
	groups    map[string]*splitGroup
	wholes    map[string][]string
	splits    map[string]port.Step
	prefix    string
	only      map[string][]string
	onlyTests map[string]map[string][]string
	reuse     *reuse
	reused    map[string]schema.StepRun
	slotBases map[string]bool
	tmpMu     sync.Mutex
	shared    map[string]*sharedTmp
	scripted  map[string]bool
	units     map[string]int
	copyTo    map[string]string
	capture   map[string]bool
	observe   func(id string, got port.ShardResults)
	reference bool
}

func newStepRunner(env Env, executor port.Executor, dir port.RunDir) *stepRunner {
	return &stepRunner{
		env: env, executor: executor, dir: dir, collect: newCollector(env), live: io.Discard, worktrees: map[string]string{},
		groups: map[string]*splitGroup{}, wholes: map[string][]string{}, reused: map[string]schema.StepRun{}, slotBases: map[string]bool{},
		shared: map[string]*sharedTmp{}, scripted: map[string]bool{}, units: map[string]int{},
		copyTo: map[string]string{},
	}
}

type reuse struct {
	from  port.RunDir
	steps map[string]schema.StepRun
}

func newReuse(dir port.RunDir, r schema.Report) *reuse {
	out := &reuse{from: dir, steps: map[string]schema.StepRun{}}
	for _, s := range r.Steps {
		switch s.Status {
		case schema.StatusPassed, schema.StatusFailed, schema.StatusTimedOut:
			out.steps[reuseKey(logical(s.ID, s.SplitOf), s.Run, s.Dir, s.Isolate)] = s
		}
	}
	return out
}

func logical(id, splitOf string) string {
	if splitOf != "" {
		return splitOf
	}
	return id
}

func reuseKey(id string, run []string, dir, isolate string) string {
	return strings.Join(append([]string{id, dir, isolate}, run...), "\x00")
}

func (u *reuse) find(step port.Step) (schema.StepRun, bool) {
	if u == nil {
		return schema.StepRun{}, false
	}
	s, ok := u.steps[reuseKey(logical(step.ID, step.SplitOf), step.Run, step.Dir, step.Isolate)]
	return s, ok
}

func (r *stepRunner) replay(step port.Step, prior schema.StepRun, inv port.Invocation) port.Outcome {
	copyFile := func(rel, to string) {
		if rel == "" {
			return
		}
		data, err := os.ReadFile(filepath.Join(r.reuse.from.Path, rel))
		if err != nil {
			return
		}
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		_ = os.WriteFile(to, data, 0o644)
	}
	copyFile(prior.Log, inv.Log)
	if inv.Results != "" {
		copyFile(prior.Results, inv.Results)
		if got, err := readResults(r.env.Registry, schema.StepRun{Splitter: step.Splitter, Results: prior.Results}, r.reuse.from); err == nil {
			r.keepResults(step, got, false)
		}
	}
	r.note(inv.Log, "reused from run "+r.reuse.from.Name+", step "+prior.ID+": the same command on the same commit")
	r.mu.Lock()
	r.reused[step.ID] = prior
	r.mu.Unlock()
	return port.Outcome{
		Status: prior.Status, ExitCode: prior.ExitCode, Reason: prior.Reason, PeakRSSKiB: prior.PeakRSSKiB,
		UserCPU: time.Duration(prior.UserCPUMS) * time.Millisecond, SystemCPU: time.Duration(prior.SystemCPUMS) * time.Millisecond,
	}
}

func (r *stepRunner) log(id string) string {
	return filepath.Join(r.dir.Path, "steps", id+".log")
}

func (r *stepRunner) unitCount(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.units[id]
}

func (r *stepRunner) results(id string) string {
	return filepath.Join(r.dir.Path, "steps", id+".json")
}

func projectKey(dir string) string {
	abs := absDir(dir)
	sum := sha256.Sum256([]byte(abs))
	return filepath.Base(abs) + "-" + hex.EncodeToString(sum[:6])
}

func absDir(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir
	}
	return abs
}

func shortKey(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:2])
}

const tmpDirName = "t"

func (r *stepRunner) scratch(root, kind, id string) string {
	return filepath.Join(root, "vtc", kind, projectKey(r.env.Dir), r.dir.Name, id)
}

type stepTmp struct {
	path string
	slot *tmpslot.Slot
	base string
	key  string
}

type sharedTmp struct {
	slot *tmpslot.Slot
	refs int
}

func (t stepTmp) hold() *os.File {
	if t.slot == nil {
		return nil
	}
	return t.slot.Hold()
}

func (r *stepRunner) slotBase(root string, step port.Step) string {
	return filepath.Join(root, shortKey(absDir(r.env.Dir), r.gate))
}

func sharedKey(base string, step port.Step) string {
	return base + "\x00" + logical(step.ID, step.SplitOf)
}

func (r *stepRunner) freshTmp(root, id string) string {
	return filepath.Join(root, tmpDirName, shortKey(absDir(r.env.Dir), r.dir.Name, id))
}

func (r *stepRunner) takeTmp(step port.Step, id string) (stepTmp, error) {
	root, err := tmpslot.Root(r.env.temp())
	if err != nil {
		return stepTmp{}, err
	}
	if r.plainGoTest(step) {
		base := r.slotBase(root, step)
		if t, ok := r.takeShared(base, sharedKey(base, step)); ok {
			return t, nil
		}
	}
	path := r.freshTmp(root, id)
	if err := tmpslot.RemoveAll(path); err != nil {
		return stepTmp{}, err
	}
	return stepTmp{path: path}, os.MkdirAll(path, 0o700)
}

func (r *stepRunner) takeShared(base, key string) (stepTmp, bool) {
	r.tmpMu.Lock()
	defer r.tmpMu.Unlock()
	if s, ok := r.shared[key]; ok {
		s.refs++
		return stepTmp{path: s.slot.Path, slot: s.slot, base: base, key: key}, true
	}
	slot, err := tmpslot.Acquire(base)
	if err != nil {
		return stepTmp{}, false
	}
	r.shared[key] = &sharedTmp{slot: slot, refs: 1}
	r.mu.Lock()
	r.slotBases[base] = true
	r.mu.Unlock()
	return stepTmp{path: slot.Path, slot: slot, base: base, key: key}, true
}

func (r *stepRunner) dropTmp(t stepTmp, remove bool) {
	if t.base != "" {
		r.tmpMu.Lock()
		defer r.tmpMu.Unlock()
		if s := r.shared[t.key]; s != nil {
			if s.refs--; s.refs > 0 {
				return
			}
			delete(r.shared, t.key)
		}
	}
	if remove {
		_ = tmpslot.RemoveAll(t.path)
	}
	if t.slot != nil {
		_ = t.slot.Release()
	}
}

const resultsRedirect = ` > "$VTC_RESULTS"`

func plainGoTest(step port.Step) bool {
	return len(step.Run) == 1 && gotest.Plain(strings.ReplaceAll(step.Run[0], ci.Quote(self())+" go-test ", "go test "), resultsRedirect)
}

func (r *stepRunner) plainGoTest(step port.Step) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.scripted[step.ID] || plainGoTest(step)
}

func (r *stepRunner) treePath(id string) string {
	return r.scratch(r.env.cache(), "worktrees", id)
}

func (r *stepRunner) addTree(ctx context.Context, id string) (string, error) {
	tree := r.treePath(id)
	if err := os.MkdirAll(filepath.Dir(tree), 0o755); err != nil {
		return "", err
	}
	r.gitMu.Lock()
	defer r.gitMu.Unlock()
	return tree, r.env.Registry.Repo.AddWorktree(ctx, r.env.Dir, tree)
}

func (r *stepRunner) inTree(tree string) string {
	return filepath.Join(tree, r.prefix)
}

func projectPrefix(ctx context.Context, env Env) string {
	p, ok := env.Registry.Repo.(prefixer)
	if !ok {
		return ""
	}
	prefix, err := p.Prefix(ctx, env.Dir)
	if err != nil {
		return ""
	}
	return prefix
}

func (r *stepRunner) removeTree(ctx context.Context, tree string) error {
	r.gitMu.Lock()
	defer r.gitMu.Unlock()
	return r.env.Registry.Repo.RemoveWorktree(ctx, r.env.Dir, tree)
}

func (r *stepRunner) run(ctx context.Context, step port.Step) port.Outcome {
	ctx, sp := trace.Start(ctx, "step", step.ID)
	out := r.runStep(ctx, keepReporters(keepTransforms(step, r.env.Environ), r.env, step.SplitOf != step.ID))
	sp.Str("status", string(out.Status))
	sp.Int("exit", int64(out.ExitCode))
	sp.Int("user_ms", out.UserCPU.Milliseconds())
	sp.Int("sys_ms", out.SystemCPU.Milliseconds())
	sp.Int("child_rss_kib", out.PeakRSSKiB)
	sp.End()
	return out
}

func (r *stepRunner) runStep(ctx context.Context, step port.Step) port.Outcome {
	inv := port.Invocation{Step: step, Dir: filepath.Join(r.env.Dir, step.Dir), Log: r.log(step.ID), AsWritten: r.reference || pinnedToGo(r.splits[step.SplitOf]), State: filepath.Join(absDir(r.env.Dir), stateDir), Gentle: runsPlaywright(step)}
	if step.Splitter != "" {
		inv.Results = r.results(step.ID)
	}
	if reason := r.ready(ctx, step); reason != "" {
		r.note(inv.Log, reason)
		return port.Outcome{Status: schema.StatusFailed, ExitCode: schema.NoExit, Reason: reason}
	}
	if prior, ok := r.reuse.find(step); ok {
		return r.replay(step, prior, inv)
	}
	if deadline, timeout, ok := r.deadline(step); ok {
		defer r.stopped(step)
		if !time.Now().Before(deadline) {
			reason := groupTimeoutReason(step, timeout)
			r.note(inv.Log, reason)
			return port.Outcome{Status: schema.StatusTimedOut, ExitCode: schema.NoExit, Reason: reason}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadlineCause(ctx, deadline, errGroupTimeout)
		defer cancel()
		return r.execute(ctx, step, inv, timeout)
	}
	return r.execute(ctx, step, inv, 0)
}

func (r *stepRunner) ready(ctx context.Context, step port.Step) string {
	split, ok := r.splits[step.ID]
	if !ok || step.SplitOf != step.ID {
		return ""
	}
	sp, err := r.env.Registry.splitter(split.Split.By)
	if err != nil {
		return sched.PlanReason(err)
	}
	req := port.SplitRequest{Step: split, Root: r.env.Dir}
	if k, ok := sp.(keeper); ok {
		if err := k.Keeps(ctx, req); err != nil {
			return sched.PlanReason(err)
		}
	}
	if err := r.unsplit(ctx, sp, req); err != nil {
		return sched.PlanReason(err)
	}
	v, ok := sp.(validator)
	if !ok {
		return ""
	}
	if err := v.Validate(ctx, req); errors.Is(err, port.ErrInvalid) {
		return sched.PlanReason(err)
	}
	return ""
}

func groupTimeoutReason(step port.Step, timeout time.Duration) string {
	return fmt.Sprintf("timed out: the timeout of %s for all shards of %s expired; process group killed", timeout, step.SplitOf)
}

func (r *stepRunner) deadline(step port.Step) (time.Time, time.Duration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[step.SplitOf]
	if !ok || g.timeout <= 0 {
		return time.Time{}, 0, false
	}
	return g.budget.start(time.Now(), g.timeout), g.timeout, true
}

func (r *stepRunner) stopped(step port.Step) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[step.SplitOf]; ok {
		g.budget.stop(time.Now())
	}
}

func (r *stepRunner) execute(ctx context.Context, step port.Step, inv port.Invocation, groupTimeout time.Duration) port.Outcome {
	tmp, err := r.takeTmp(step, step.ID)
	if err != nil {
		reason := fmt.Sprintf("create TMPDIR: %v", err)
		r.note(inv.Log, reason)
		return port.Outcome{Status: schema.StatusFailed, ExitCode: schema.NoExit, Reason: reason}
	}
	inv.TmpDir, inv.Hold, inv.Shared = tmp.path, tmp.hold(), tmp.base != ""
	var tree string
	if step.Isolate == port.IsolateWorktree {
		if tree, err = r.addTree(ctx, step.ID); err != nil {
			reason := fmt.Sprintf("create worktree: %v", err)
			r.note(inv.Log, reason)
			r.dropTmp(tmp, true)
			return port.Outcome{Status: schema.StatusFailed, ExitCode: schema.NoExit, Reason: reason}
		}
		inv.Dir = filepath.Join(r.inTree(tree), step.Dir)
	}
	out := r.executor.Execute(ctx, inv)
	if out.Status == schema.StatusCancelled && errors.Is(context.Cause(ctx), errGroupTimeout) {
		out.Status, out.ExitCode, out.Reason = schema.StatusTimedOut, schema.NoExit, groupTimeoutReason(step, groupTimeout)
		r.note(inv.Log, out.Reason)
	}
	if tree != "" && out.ExitCode == exitNotFound {
		hint := "exit 127 (command not found) in an isolated worktree, a clean checkout of HEAD: a file made by a need or an untracked file is not there (fix: commit it, or drop isolate)"
		out.Reason += "; " + hint
		r.note(inv.Log, hint)
	}
	if inv.Results != "" {
		r.copyResults(step.ID, inv.Results)
		if got, ok := r.collect.collect(step, inv.Results, inv.Log); ok {
			r.keepResults(step, got, out.Status == schema.StatusPassed)
		}
	}
	r.dropTmp(tmp, !r.keepTmp)
	if tree != "" {
		r.release(context.WithoutCancel(ctx), step.ID, tree, out.Status, inv.Log)
	}
	return out
}

func (r *stepRunner) keepResults(step port.Step, got port.ShardResults, passed bool) {
	if r.observe != nil {
		r.observe(step.ID, got)
	}
	for _, t := range got.Flaky {
		fmt.Fprintf(r.live, "flaky    %s  %s\n", t.Name, t.Result)
	}
	if line := wayLine(got.Way); line != "" {
		fmt.Fprintf(r.live, "way      %s  %s\n", step.ID, line)
	}
	r.mu.Lock()
	g, grouped := r.groups[step.SplitOf]
	if grouped {
		g.results[step.ID] = got
	}
	r.mu.Unlock()
	if !grouped && passed {
		r.collect.record(step, got)
	}
}

func (r *stepRunner) release(ctx context.Context, id, tree string, status schema.Status, log string) {
	if status == schema.StatusFailed || status == schema.StatusTimedOut {
		r.mu.Lock()
		r.worktrees[id] = tree
		r.mu.Unlock()
		r.note(log, "worktree kept for inspection at "+tree+" (remove it with git worktree remove)")
		return
	}
	if err := r.removeTree(ctx, tree); err != nil {
		r.note(log, fmt.Sprintf("remove worktree: %v", err))
	}
}

func (r *stepRunner) Expand(ctx context.Context, step port.Step) ([]port.Step, error) {
	if len(step.Needs) == 0 && step.Isolate != port.IsolateWorktree {
		ctx = taking(ctx)
	}
	ctx, planning := trace.Start(ctx, "split-plan", step.ID)
	shards, err := r.expand(ctx, step)
	planning.Int("shards", int64(len(shards)))
	planning.End()
	return shards, err
}

func (r *stepRunner) expand(ctx context.Context, step port.Step) ([]port.Step, error) {
	step = lockWebServer(r.env, step, r.live)
	sp, err := r.env.Registry.splitter(step.Split.By)
	if err != nil {
		return nil, err
	}
	whole, err := sp.Whole(step)
	if err != nil {
		return nil, err
	}
	g := &splitGroup{results: map[string]port.ShardResults{}}
	root := r.env.Dir
	if step.Isolate == port.IsolateWorktree {
		if g.tree, err = r.addTree(ctx, step.ID+"#plan"); err != nil {
			return nil, fmt.Errorf("create the planning worktree: %w", err)
		}
		root = r.inTree(g.tree)
	}
	if g.req, err = r.env.request(step, r.jobs, r.only[step.ID], r.onlyTests[step.ID], r.live); err != nil {
		r.drop(ctx, g)
		return nil, err
	}
	trace.File(ctx, "read", r.env.times().Path(step.ID))
	trace.File(ctx, "read", r.env.times().Path(step.ID))
	g.req.Root = root
	p, err := sp.Plan(ctx, g.req)
	if only, ok := onlyMarked(r.env, step, whole, p, err, r.live); ok {
		p, err = only, nil
	}
	switch {
	case err == nil:
		p.Note = narrowNote(p.Note, g.req.Only)
	case errors.Is(err, port.ErrInvalid) || ctx.Err() != nil:
		r.drop(ctx, g)
		return nil, err
	case !keeps(ctx, sp, g.req):
		r.drop(ctx, g)
		return nil, err
	default:
		fmt.Fprintf(r.live, "split    %s  cannot be planned, so it runs unsplit as one shard: %v\n", step.ID, err)
		p, g.fallback = port.SplitPlan{Shards: []port.Shard{{Run: whole}}, Note: "planning failed: " + err.Error()}, true
	}
	g.req.Cut, g.req.Units, g.fallback = p.Cut, p.Units, g.fallback || p.Whole
	g.merge = p.Merge
	r.collect.planned(step.ID, g.req, p)
	r.collect.watching(ctx, step.ID, g.req, p)
	shards, sum := shard.Of(step, p)
	if len(shards) > 0 {
		r.prepare(shards[0].ID, p)
	}
	g.timeout = step.Timeout
	r.mu.Lock()
	for i := range shards {
		shards[i].Timeout = 0
		r.units[shards[i].ID] = len(p.Shards[i].Units)
	}
	r.mu.Unlock()
	if r.capture[step.ID] && !g.fallback && len(g.req.Only) == 0 && len(g.req.OnlyTests) == 0 {
		r.captureReplay(step, p.Units.All, shards)
	}
	for i := range shards {
		shards[i] = keepReporters(shards[i], r.env, len(shards) > 1)
	}
	if err := r.scripts(shards); err != nil {
		r.drop(ctx, g)
		return nil, err
	}
	r.mu.Lock()
	r.groups[step.ID] = g
	r.mu.Unlock()
	fmt.Fprintf(r.live, "split    %s  %s\n", step.ID, splitLine(sum))
	return shards, nil
}

func splitLine(sum port.SplitSummary) string {
	line := fmt.Sprintf("%s by %s", plural(sum.Shards, "shard"), sum.Splitter)
	if !sum.Balanced {
		line += ", unbalanced"
	}
	if sum.Note != "" {
		line += ": " + sum.Note
	}
	return line
}

func (r *stepRunner) scripts(shards []port.Step) error {
	for i := range shards {
		for j, command := range shards[i].Run {
			if len(command) <= scriptLimit {
				continue
			}
			path := filepath.Join(r.dir.Path, "steps", fmt.Sprintf("%s.%d.sh", shards[i].ID, j+1))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(command+"\n"), 0o644); err != nil {
				return err
			}
			if plainGoTest(shards[i]) {
				r.mu.Lock()
				r.scripted[shards[i].ID] = true
				r.mu.Unlock()
			}
			shards[i].Run[j] = "sh '" + strings.ReplaceAll(path, "'", `'\''`) + "'"
		}
	}
	return nil
}

func (r *stepRunner) Check(ctx context.Context, step port.Step, shards []schema.StepRun) error {
	ctx, checking := trace.Start(ctx, "split-check", step.ID)
	defer checking.End()
	r.mu.Lock()
	g := r.groups[step.ID]
	r.mu.Unlock()
	if g == nil {
		return nil
	}
	defer r.drop(context.WithoutCancel(ctx), g)
	r.mergeReports(ctx, step, g, shards)
	passed, err := r.check(ctx, step, g, shards)
	if err != nil {
		r.note(r.log(step.ID+sched.CheckSuffix), err.Error())
		return err
	}
	if !passed {
		return nil
	}
	results := map[string]port.ShardResults{}
	for _, s := range shards {
		r.mu.Lock()
		got, ok := g.results[s.ID]
		r.mu.Unlock()
		if ok {
			results[s.ID] = got
			r.collect.record(port.Step{ID: s.ID, SplitOf: step.ID, Splitter: step.Split.By}, got)
			r.collect.overhead(step.ID, s, got)
		}
	}
	r.collect.learn(ctx, r.live, step.ID, results)
	return nil
}

func (r *stepRunner) check(ctx context.Context, step port.Step, g *splitGroup, shards []schema.StepRun) (bool, error) {
	select {
	case <-ctx.Done():
		return false, nil
	default:
	}
	for _, s := range shards {
		if s.Status != schema.StatusPassed {
			return false, nil
		}
	}
	if g.fallback {
		return true, nil
	}
	ran := make([]port.ShardResults, 0, len(shards))
	for _, s := range shards {
		r.mu.Lock()
		got, ok := g.results[s.ID]
		r.mu.Unlock()
		if !ok {
			return false, fmt.Errorf("%s wrote no readable results", s.ID)
		}
		ran = append(ran, got)
	}
	sp, err := r.env.Registry.splitter(step.Split.By)
	if err != nil {
		return false, err
	}
	if err := sp.Check(ctx, g.req, ran); err != nil {
		return false, err
	}
	return true, nil
}

func (r *stepRunner) drop(ctx context.Context, g *splitGroup) {
	if g.tree == "" {
		return
	}
	if err := r.removeTree(ctx, g.tree); err != nil {
		fmt.Fprintf(r.live, "vtc: remove the planning worktree %s: %v\n", g.tree, err)
	}
	g.tree = ""
}

func openLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

func (r *stepRunner) note(log, msg string) {
	f, err := openLog(log)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "vtc: %s\n", msg)
}

func (r *stepRunner) pruneSlots() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for base := range r.slotBases {
		tmpslot.Prune(base)
	}
}

func (r *stepRunner) finish(steps []schema.StepRun) {
	run := filepath.Dir(r.treePath("x"))
	_ = os.Remove(run)
	_ = os.Remove(filepath.Dir(run))
	if root, err := tmpslot.Root(r.env.temp()); err == nil {
		_ = os.Remove(filepath.Join(root, tmpDirName))
	}
	r.pruneSlots()
	for i := range steps {
		id := steps[i].ID
		if _, err := os.Stat(r.log(id)); err == nil {
			steps[i].Log = filepath.ToSlash(filepath.Join("steps", id+".log"))
		}
		if _, err := os.Stat(r.results(id)); err == nil && steps[i].Splitter != "" {
			steps[i].Results = filepath.ToSlash(filepath.Join("steps", id+".json"))
		}
		if tree, ok := r.worktrees[id]; ok {
			steps[i].Worktree = tree
		}
		if w, ok := r.wholes[steps[i].SplitOf]; ok {
			steps[i].Whole = w
		}
		if prior, ok := r.reused[id]; ok {
			steps[i].ReusedFrom, steps[i].WallMS = r.reuse.from.Name, prior.WallMS
		}
	}
}
