package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/otlp"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const recordsVar = "VTC_RUN_RECORDS"

var branchVars = []string{"GITHUB_HEAD_REF", "GITHUB_REF_NAME", "CI_COMMIT_REF_NAME", "BUILDKITE_BRANCH", "CIRCLE_BRANCH", "BRANCH_NAME"}

func (env Env) recordsKeep() int {
	v, ok := lookupEnv(env.Environ, recordsVar)
	if !ok {
		return runrec.DefaultKeep
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return runrec.DefaultKeep
	}
	return n
}

func (env Env) branch(ctx context.Context) string {
	for _, k := range branchVars {
		if v, ok := lookupEnv(env.Environ, k); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return gitrepo.Branch(ctx, env.Dir)
}

type recordFeed struct {
	sink    recordSink
	mu      sync.Mutex
	results map[string]port.ShardResults
	before  map[string]map[string]time.Duration
}

func newRecordFeed(env Env, g port.Gate) *recordFeed {
	sink := env.recordSink()
	if !sink.on() {
		return nil
	}
	f := &recordFeed{sink: sink, results: map[string]port.ShardResults{}, before: map[string]map[string]time.Duration{}}
	for _, s := range g.Steps {
		if s.Split == nil {
			continue
		}
		if got, err := env.times().Load(s.ID, s.Split.By); err == nil && got != nil {
			f.before[s.ID] = got
		}
	}
	return f
}

func (f *recordFeed) observe(next func(string, port.ShardResults)) func(string, port.ShardResults) {
	if f == nil {
		return next
	}
	return func(id string, got port.ShardResults) {
		f.mu.Lock()
		f.results[id] = got
		f.mu.Unlock()
		if next != nil {
			next(id, got)
		}
	}
}

func (f *recordFeed) write(ctx context.Context, env Env, report schema.Report, stderr io.Writer) {
	if f == nil || report.Status == "" {
		return
	}
	f.mu.Lock()
	rec := runrec.Build(runrec.Input{ID: report.Name, Kind: runrec.KindRun, Report: report, Results: f.results, Before: f.before, Branch: env.branch(ctx), OS: runtime.GOOS, Arch: runtime.GOARCH})
	f.mu.Unlock()
	f.sink.emit(ctx, env, rec, stderr)
}

type recordSink struct {
	keep   int
	otel   otlp.Config
	export bool
	warn   string
}

func (env Env) recordSink() recordSink {
	s := recordSink{keep: env.recordsKeep()}
	s.otel, s.export, s.warn = otlp.FromEnv(env.Environ)
	return s
}

func (s recordSink) on() bool {
	return s.keep > 0 || s.export || s.warn != ""
}

func (s recordSink) emit(ctx context.Context, env Env, rec runrec.Record, stderr io.Writer) {
	if s.keep > 0 {
		if _, err := runrec.Write(env.store().Root, rec, s.keep); err != nil {
			fmt.Fprintf(stderr, "vtc: warning: %v\n", err)
		}
	}
	if s.warn != "" {
		fmt.Fprintf(stderr, "vtc: warning: %s\n", s.warn)
	}
	if !s.export {
		return
	}
	if err := otlp.Export(context.WithoutCancel(ctx), &http.Client{}, s.otel, rec); err != nil {
		fmt.Fprintf(stderr, "vtc: warning: OpenTelemetry export failed: %v\n", err)
	}
}

type shardUse struct {
	user, system []time.Duration
	rss          []int64
}

func newShardUse(n int) *shardUse {
	return &shardUse{user: make([]time.Duration, n), system: make([]time.Duration, n), rss: make([]int64, n)}
}

func (u *shardUse) add(k int, o port.Outcome) {
	if u == nil || k >= len(u.rss) {
		return
	}
	u.user[k], u.system[k], u.rss[k] = o.UserCPU, o.SystemCPU, o.PeakRSSKiB
}

func (u *shardUse) totals() (int64, int64, int64) {
	if u == nil {
		return 0, 0, 0
	}
	var user, system time.Duration
	var peak int64
	for k := range u.rss {
		user, system, peak = user+u.user[k], system+u.system[k], max(peak, u.rss[k])
	}
	return user.Milliseconds(), system.Milliseconds(), peak
}

func writeShardRecord(ctx context.Context, env Env, gate string, plan ci.Plan, rec ci.Record, stream []byte, start time.Time, use *shardUse, stderr io.Writer) {
	sink := env.recordSink()
	if !sink.on() {
		return
	}
	id := fmt.Sprintf("%s#shard%d", rec.Task, rec.Shard)
	status := schema.StatusFailed
	if rec.Passed {
		status = schema.StatusPassed
	}
	exit := 0
	for _, c := range rec.ExitCodes {
		if c != 0 {
			exit = c
		}
	}
	user, system, peak := use.totals()
	step := schema.StepRun{ID: id, SplitOf: rec.Task, Splitter: gotestName, Status: status, ExitCode: exit, WallMS: rec.WallMS, UserCPUMS: user, SystemCPUMS: system, PeakRSSKiB: peak}
	if rec.Shard >= 0 && rec.Shard < len(plan.Shards) {
		step.EstimateMS = plan.Shards[rec.Shard].EstimateMS
	}
	report := schema.Report{Tool: "vtc", Version: Version, Gate: gate, Mode: schema.ModeParallel, HostCPUs: env.CPUs, Start: start.UTC(), WallMS: rec.WallMS, Status: status,
		Git: &schema.Git{Head: rec.Identity.Commit, Tree: rec.Identity.Tree}, Steps: []schema.StepRun{step}}
	results := map[string]port.ShardResults{}
	if sp, ok := env.Registry.Splitters[step.Splitter]; ok {
		if got, err := sp.Read(bytes.NewReader(stream), io.Discard); err == nil {
			results[id] = got
		}
	}
	var before map[string]map[string]time.Duration
	if times, err := env.times().Load(rec.Task, step.Splitter); err == nil && times != nil {
		before = map[string]map[string]time.Duration{rec.Task: times}
	}
	name := runName(start, cmp.Or(shortRef(rec.Identity.Commit), "nocommit"), schema.Mode(fmt.Sprintf("shard%d", rec.Shard)), rec.Task)
	r := runrec.Build(runrec.Input{ID: name, Kind: runrec.KindShard, Task: rec.Task, Shard: &runrec.ShardOf{Index: rec.Shard, Of: rec.Of}, Report: report,
		Results: results, Before: before, Branch: env.branch(ctx), Flaky: rec.Flaky, OS: runtime.GOOS, Arch: runtime.GOARCH})
	sink.emit(ctx, env, r, stderr)
}
