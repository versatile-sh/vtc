package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/core/affect"
	"github.com/versatile-sh/vtc/core/shadow"
	"github.com/versatile-sh/vtc/internal/split/playwright"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/port"
)

const (
	playwrightPlanFile  = ".vtc/playwright-plan.json"
	playwrightTimesFile = ".vtc/playwright-times.json"
	playwrightShardDir  = ".vtc/playwright"
	playwrightRecord    = "record.json"
	playwrightReport    = "report.json"
	playwrightJUnit     = "junit.xml"
	playwrightLog       = "log.txt"
	playwrightTimes     = "times.json"
	playwrightList      = "list.txt"
	playwrightBlob      = "blob.zip"
	recordSchema        = 1
)

var playwrightCommand = command{
	name: "playwright", args: "plan|test|check|times ...", example: "vtc playwright plan e2e --shards 4",
	summary: "Shard a split: playwright task across CI machines: plan, run one shard, check, merge timings.",
	about: "vtc playwright plan <task> --shards n   lists the suite with npx playwright test --list (no browser starts), packs it into\n" +
		"n shards by recorded time, keeping every serial group whole, and writes the plan.\n" +
		"vtc playwright test --plan <file> --shard <i>   runs shard i, from 0, with the plan's test list; writes its record.\n" +
		"vtc playwright check <plan> <record...>   proves every listed test ran exactly once, merges the reports and\n" +
		"writes the JUnit and the Markdown summary.\n" +
		"vtc playwright times merge <file|record dir...>   merges the timings of many shards for the next plan.\n" +
		"With no timing recorded yet, a plan hands the split to Playwright's own --shard i/n and says so.\n" +
		"Flags: --gate, --cwd, --out, --times, --level, --shards, --plan, --shard, --junit, --summary (see each form above).",
	options: []option{gateOption, cwdOption},
}

var (
	playwrightPlanForm = command{name: "playwright plan", options: []option{
		{[]string{"shards"}, "<n>", "the number of shards, one per machine or CI job"},
		{[]string{"out"}, "<file>", "where to write the plan (default " + playwrightPlanFile + ")"},
		{[]string{"times"}, "<file>", "the timing file merged from earlier shards (default " + playwrightTimesFile + ")"},
		{[]string{"level"}, "<auto|file|test>", "how finely a file may be cut across shards (default the step's level, else auto)"},
		{[]string{"since"}, "<rev>", "plan only the tests whose specs import a file changed since rev; every test when unsure"},
		{[]string{"all"}, "", "plan every test: without it, a step with select: playwright plans only what the change since the default branch reaches"},
		gateOption, cwdOption,
	}}
	playwrightTestForm = command{name: "playwright test", options: []option{
		{[]string{"plan"}, "<file>", "the plan file (default " + playwrightPlanFile + ")"},
		{[]string{"shard"}, "<i>", "the shard to run, from 0"},
		{[]string{"out"}, "<dir>", "where to write the record (default " + playwrightShardDir + "/<i>)"},
		{[]string{"blob"}, "", "also leave Playwright's blob report in the record, for playwright check --reports"},
		{[]string{"cache"}, "", "replay files whose tests, imports and run facts are unchanged since they last passed whole"},
		gateOption, cwdOption,
	}}
	playwrightCheckForm = command{name: "playwright check", options: []option{
		{[]string{"junit"}, "<file>", "write the merged JUnit XML"},
		{[]string{"summary"}, "<file>", "write a Markdown summary, for example to $GITHUB_STEP_SUMMARY"},
		{[]string{"reports"}, "", "write the HTML, JUnit and JSON reports the config names, whole, from shards run with --blob"},
		cwdOption,
	}}
	playwrightTimesForm = command{name: "playwright times", options: []option{
		{[]string{"out"}, "<file>", "where to write the merged file (default " + playwrightTimesFile + ")"},
		cwdOption,
	}}
)

type shardRecord struct {
	Schema   int    `json:"schema"`
	Plan     string `json:"plan"`
	Task     string `json:"task"`
	Shard    int    `json:"shard"`
	Of       int    `json:"of"`
	Version  string `json:"version"`
	ExitCode int    `json:"exit_code"`
	WallMS   int64  `json:"wall_ms"`
	Empty    bool   `json:"empty,omitempty"`
}

func playwrightCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return helpError{playwrightCommand}
	}
	switch args[0] {
	case "plan":
		return playwrightPlanCmd(ctx, env, args[1:], stdout)
	case "test":
		return playwrightTestCmd(ctx, env, args[1:], stdout)
	case "check":
		return playwrightCheckCmd(ctx, env, args[1:], stdout)
	case "times":
		return playwrightTimesCmd(env, args[1:], stdout)
	case "-h", "--help", "help":
		return helpError{playwrightCommand}
	}
	return badUsage(fmt.Sprintf("unknown playwright command %q: use plan, test, check or times", args[0]))
}

func (env Env) pwPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(env.Dir, p)
}

func pwWrite(path string, data []byte) error {
	clean := filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(clean), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(clean, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type playwrightTarget struct {
	gate    string
	trust   int
	step    port.Step
	dir     string
	opts    playwrightsplit.Options
	environ []string
	tests   *playwright.Tests
}

func playwrightTask(env Env, gateName, id string) (playwrightTarget, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return playwrightTarget{}, err
	}
	g, err := pickGate(cfg, gateName)
	if err != nil {
		return playwrightTarget{}, err
	}
	i := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == id })
	if i < 0 {
		return playwrightTarget{}, codedUsage(codeUnknownTarget, fmt.Sprintf("no task %q in gate %s", id, g.Name))
	}
	s := g.Steps[i]
	if s.Split == nil || s.Split.By != playwrightsplit.Name {
		return playwrightTarget{}, badUsage(fmt.Sprintf("task %q is not a split playwright step (fix: give it split: with by: playwright)", id))
	}
	opts, err := playwrightsplit.ParseOptions(s)
	if err != nil {
		return playwrightTarget{}, err
	}
	t := playwrightTarget{gate: g.Name, trust: g.Trust, step: s, dir: filepath.Join(env.Dir, s.Dir), opts: opts, environ: slices.Clone(env.Environ)}
	for k, v := range s.Env {
		t.environ = slices.DeleteFunc(t.environ, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
		t.environ = append(t.environ, k+"="+v)
	}
	var runner playwright.Runner = playwright.ExecEnv(t.environ)
	if sp, ok := env.Registry.Splitters[playwrightsplit.Name].(playwrightsplit.Splitter); ok && sp.Runner != nil {
		runner = sp.Runner
		if e, ok := runner.(interface {
			WithEnv(map[string]string) playwright.Runner
		}); ok && len(s.Env) > 0 {
			runner = e.WithEnv(s.Env)
		}
	}
	if t.tests, err = playwright.New(runner); err != nil {
		return playwrightTarget{}, err
	}
	return t, nil
}

func playwrightPlanCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := playwrightPlanForm
	fs := flagSet(c)
	shards := fs.Int("shards", 0, "")
	out := fs.String("out", playwrightPlanFile, "")
	timesPath := fs.String("times", "", "")
	level := fs.String("level", "", "")
	since := fs.String("since", "", "")
	all := fs.Bool("all", false, "")
	gate := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return badUsage("playwright plan takes one task: vtc playwright plan <task> --shards n")
	}
	if *all && *since != "" {
		return badUsage("playwright plan --all plans every test: drop --since")
	}
	if *shards < 1 {
		return badUsage("--shards must be at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	t, err := playwrightTask(env, *gate, positional[0])
	if err != nil {
		return err
	}
	times, source, err := loadPlaywrightTimes(env, t.step.ID, *timesPath)
	if err != nil {
		return err
	}
	scopeWhy := ""
	if *since == "" {
		*since, scopeWhy = playwrightScope(ctx, env, t, *all)
	}
	listing, base, why, err := playwrightListing(ctx, env, t, *since)
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	version, supported, err := t.tests.Support(ctx, t.dir, listing)
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	if err := listing.LostReporter(version); err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	if err := listing.LeftOut(); err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	tree, err := playwright.TreeOf(t.dir, listing)
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	in := playwright.Input{Listing: listing, Args: t.opts.Args, Times: times, Count: *shards, Level: cmpOr(*level, t.opts.Level), Mode: playwright.ModeGrep,
		Reporters: []string{"junit", "line"}, Shared: t.opts.Shared, Overhead: t.opts.Overhead, Default: t.opts.Default,
		Workers: listing.Workers, FullyParallel: listing.FullyParallel, Narrowed: base != "", Output: listing.Output(t.dir)}
	if supported {
		in.Mode = playwright.ModeList
	}
	plan, err := playwright.Build(in)
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	plan.Dir = t.step.Dir
	plan.Changed = base
	data, err := playwright.File{Gate: t.gate, Task: t.step.ID, Version: version, Tree: &tree, Cache: playwright.CacheRootsOf(t.dir, listing), Suite: listing.Suite, Run: newPlanRun(env), Plan: plan, Config: fromDir(t.dir, listing.Merged()), Reports: fromDirs(t.dir, listing.ReportPaths())}.Bytes()
	if err != nil {
		return err
	}
	path := env.pwPath(*out)
	if err := pwWrite(path, data); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "plan     %s: %s in %s by %s%s\n", t.step.ID, plural(len(plan.Tests), "test"), plural(len(plan.Shards), "shard"), plan.Mode, methodText(plan))
	fmt.Fprintf(stdout, "times    %s\n", source)
	if scopeWhy != "" {
		fmt.Fprintf(stdout, "scope    all: %s\n", scopeWhy)
	}
	if why != "" {
		fmt.Fprintf(stdout, "changed  %s\n", why)
	}
	if plan.Mode == playwright.ModeShard {
		fmt.Fprintf(stdout, "note     %s\n", plan.Reason)
	}
	for _, n := range plan.Notes {
		fmt.Fprintf(stdout, "note     %s\n", n)
	}
	for _, s := range plan.Shards {
		if plan.Mode == playwright.ModeShard {
			fmt.Fprintf(stdout, "shard %d  Playwright's own --shard %d/%d\n", s.Index-1, s.Index, s.Count)
			continue
		}
		fmt.Fprintf(stdout, "shard %d  %s, estimate %s\n", s.Index-1, plural(len(s.IDs), "test"), s.Cost.Round(time.Millisecond))
	}
	fmt.Fprintf(stdout, "written  %s\n", path)
	return nil
}

func playwrightScope(ctx context.Context, env Env, t playwrightTarget, all bool) (string, string) {
	if all {
		return "", "--all"
	}
	if t.step.Select == nil || (t.step.Select.By != playwrightsplit.Name && t.step.Select.By != playwrightsplit.CoverageName) {
		return "", "the step has no select: playwright, so nothing maps a change to its tests"
	}
	if scope := changedScope(ctx, env, false); scope.all {
		return "", scope.why
	}
	base, err := defaultBase(ctx, env)
	if err != nil {
		return "", "no base revision: " + err.Error()
	}
	if why := nothingNewOnDefault(ctx, env, base); why != "" {
		return "", why
	}
	return base, ""
}

func playwrightListing(ctx context.Context, env Env, t playwrightTarget, since string) (playwright.Listing, string, string, error) {
	if since == "" {
		listing, err := t.tests.List(ctx, t.dir, t.opts.Args)
		return listing, "", "", err
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, since)
	if err != nil {
		return playwright.Listing{}, "", "", err
	}
	why := ch.Unknown
	if len(t.opts.Shared) > 0 {
		why = "shared projects run in every shard"
	}
	if why != "" {
		listing, err := t.tests.List(ctx, t.dir, t.opts.Args)
		return listing, "", "every test, since " + why, err
	}
	changed := make([]string, 0, len(ch.Files))
	for _, f := range ch.Files {
		if f != stateDir && !strings.HasPrefix(f, stateDir+"/") {
			changed = append(changed, filepath.Join(env.Dir, filepath.FromSlash(f)))
		}
	}
	graph := playwright.Graph{CacheDir: filepath.Join(env.Dir, stateDir, "jsgraph", t.step.ID), Now: env.Now}
	cov, note, err := trustedCoverage(ctx, env, t)
	if err != nil {
		return playwright.Listing{}, "", "", err
	}
	reach, err := t.tests.ReachedBy(ctx, t.dir, t.opts.Args, ch.Base, changed, graph, cov)
	if err != nil {
		return playwright.Listing{}, "", "", err
	}
	if reach.All {
		return reach.Listing, "", "every test, since " + reach.Reason + note, nil
	}
	return reach.Planned(), ch.Base, fmt.Sprintf("%s import a file changed since %s%s%s", plural(len(reach.Listing.Tests), "test"), short(ch.Base), note, whyText(reach)), nil
}

func trustedCoverage(ctx context.Context, env Env, t playwrightTarget) (*playwright.Coverage, string, error) {
	if t.step.Select == nil || t.step.Select.By != playwrightsplit.CoverageName {
		return nil, "", nil
	}
	entries, err := env.ledger().Load()
	if err != nil {
		return nil, "", err
	}
	streak := shadow.StreaksOf(entries, t.gate, map[string]string{t.step.ID: affect.OwnSelector(t.step)})[t.step.ID]
	if t.trust == 0 || streak < t.trust {
		return nil, fmt.Sprintf(" (coverage not used: selection not trusted yet, %d agreements in a row, trust needs %d)", streak, t.trust), nil
	}
	facts, err := t.tests.Facts(ctx, t.dir, t.opts.Args, t.step.Env)
	if err != nil {
		return nil, "", err
	}
	cov, why := playwright.OpenCoverage(ctx, env.Registry.Repo, env.Dir, filepath.Join(env.Dir, stateDir), t.step.ID, facts)
	if cov == nil {
		return nil, " (coverage not used: " + why + ")", nil
	}
	return cov, " or exercised changed application source", nil
}

func fromDir(dir, path string) string {
	rel, err := filepath.Rel(dir, path)
	if path == "" || err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

func fromDirs(dir string, paths []string) []string {
	var out []string
	for _, p := range paths {
		out = append(out, fromDir(dir, p))
	}
	return out
}

func methodText(p playwright.Plan) string {
	if p.Method == "" {
		return ""
	}
	return " (" + p.Method + ")"
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func loadPlaywrightTimes(env Env, task, path string) (playwright.Times, string, error) {
	explicit := path != ""
	if !explicit {
		path = playwrightTimesFile
	}
	f, err := timing.Read(env.pwPath(path))
	switch {
	case err == nil:
		times := playwright.TimesOf(f)
		return times, fmt.Sprintf("%s timed in %s", plural(len(times), "test"), path), nil
	case explicit || !errors.Is(err, os.ErrNotExist):
		return nil, "", fmt.Errorf("read timings: %w", err)
	}
	local, err := env.times().Load(task, playwrightsplit.Name)
	if err != nil {
		return nil, "", err
	}
	times := make(playwright.Times, len(local))
	for id, d := range local {
		times[id] = d
	}
	return times, fmt.Sprintf("%s timed by local runs under .vtc/times", plural(len(times), "test")), nil
}

func playwrightTestCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := playwrightTestForm
	fs := flagSet(c)
	planPath := fs.String("plan", playwrightPlanFile, "")
	shardText := fs.String("shard", "", "")
	outDir := fs.String("out", "", "")
	gate := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	useCache := fs.Bool("cache", false, "")
	blob := fs.Bool("blob", false, "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("playwright test takes no arguments: vtc playwright test --plan <file> --shard <i>")
	}
	shard, err := strconv.Atoi(*shardText)
	if err != nil || shard < 0 {
		return badUsage("--shard takes the index of a shard, from 0")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Clean(env.pwPath(*planPath)))
	if err != nil {
		return err
	}
	file, err := playwright.ParseFile(data)
	if err != nil {
		return err
	}
	plan := file.Plan
	if shard >= len(plan.Shards) {
		return badUsage(fmt.Sprintf("--shard %d: the plan has %s", shard, plural(len(plan.Shards), "shard")))
	}
	t, err := playwrightTask(env, cmpOr(*gate, file.Gate), file.Task)
	if err != nil {
		return err
	}
	listing, err := refuseStalePlan(ctx, t, file, stdout)
	if err != nil {
		return fmt.Errorf("shard %d refused: %w", shard, err)
	}
	dir := *outDir
	if dir == "" {
		dir = filepath.Join(playwrightShardDir, strconv.Itoa(shard))
	}
	dir = env.pwPath(dir)
	if err := cleanPlaywrightRecord(dir); err != nil {
		return err
	}
	rec := shardRecord{Schema: recordSchema, Plan: playwright.PlanID(data), Task: file.Task, Shard: shard, Of: len(plan.Shards), Version: file.Version}
	listPath := filepath.Join(dir, playwrightList)
	start := env.Now()
	run := plan
	var rc *pwCache
	switch {
	case !*useCache || len(plan.Shards[shard].IDs) == 0:
	case listing.Focused() != "":
		fmt.Fprintf(stdout, "cache    off: the suite has a test.only (%s)\n", listing.Focused())
	default:
		var why string
		if rc, why = openPlaywrightCache(ctx, env, t, file, shard); rc == nil {
			fmt.Fprintf(stdout, "cache    off: %s\n", why)
		} else {
			run = plan.Without(shard, rc.replay)
		}
	}
	argv, err := run.Select(shard+1, listPath)
	if err != nil {
		return err
	}
	reportPath := filepath.Join(dir, playwrightReport)
	kept, whole := playwright.KeepsReporters(file.Version), len(plan.Shards) == 1 && argv != nil && (rc == nil || len(rc.replay) == 0)
	if kept && whole {
		defer copyReports(listing, dir, stdout)
	} else if err := clearReports(listing, *blob, stdout); err != nil {
		return err
	}
	switch {
	case argv == nil && rc != nil:
	case argv == nil:
		rec.Empty = true
		if err := pwWrite(reportPath, []byte(`{"suites":[]}`)); err != nil {
			return err
		}
	default:
		var log bytes.Buffer
		environ := append(slices.Clone(t.environ), "PLAYWRIGHT_JSON_OUTPUT_FILE="+reportPath, "PLAYWRIGHT_JUNIT_OUTPUT_FILE="+filepath.Join(dir, playwrightJUnit))
		if *blob && run.Holds(plan, shard) {
			argv = playwright.WithBlob(argv)
			environ = append(environ, playwright.BlobEnv+"="+filepath.Join(dir, playwrightBlob))
		}
		if kept {
			argv = playwright.AddReporters(argv)
		}
		if kept && !whole {
			reports, err := os.MkdirTemp(env.temp(), "vtc-playwright-")
			if err != nil {
				return err
			}
			defer func() { _ = os.RemoveAll(reports) }()
			environ = playwright.ReportFolders(environ, reports)
		}
		var code int
		runShard := func() (rerr error) {
			code, rerr = playwright.ExecuteWaiting(ctx, t.dir, environ, argv, &log)
			return rerr
		}
		var err error
		if fixed, ok := playwright.FindFixedPortServer(t.dir); ok {
			fmt.Fprintf(stdout, "webserver %s:%d pins a port, so the shards of this checkout run one at a time; set a port per shard to run them together\n", fixed.File, fixed.Line)
			err = playwright.WithLock(ctx, filepath.Join(t.dir, ".vtc", "playwright-webserver.lock"), runShard)
		} else {
			err = runShard()
		}
		if werr := pwWrite(filepath.Join(dir, playwrightLog), log.Bytes()); werr != nil {
			return werr
		}
		if err != nil {
			return err
		}
		rec.ExitCode = code
	}
	if _, missing := os.Stat(reportPath); rc != nil && (argv == nil || missing == nil) {
		ok, err := rc.finish(reportPath, argv != nil, rec.ExitCode, func() map[string]string {
			if again, _ := openPlaywrightCache(ctx, env, t, file, shard); again != nil {
				return again.keys
			}
			return map[string]string{}
		}, stdout)
		if err != nil {
			return err
		}
		if argv == nil && !ok {
			rec.ExitCode = 1
		}
	}
	rec.WallMS = env.Now().Sub(start).Milliseconds()
	verdict, err := recordShard(env, dir, reportPath, plan, shard, &rec)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "shard %d of %d: %s in %s, %s; record %s\n", shard, len(plan.Shards), verdict, textDuration(rec.WallMS), plural(len(plan.Shards[shard].IDs), "test"), dir)
	if rec.ExitCode != 0 || verdict != "PASS" {
		fmt.Fprintf(stdout, "log      %s\n", filepath.Join(dir, playwrightLog))
		return errFailed
	}
	return nil
}

func recordShard(env Env, dir, reportPath string, plan playwright.Plan, shard int, rec *shardRecord) (string, error) {
	verdict := "PASS"
	raw, err := os.ReadFile(filepath.Clean(reportPath))
	var report playwright.Report
	if err == nil {
		report, err = playwright.ReadReport(raw)
	}
	switch {
	case err != nil && !rec.Empty:
		verdict = "FAIL (no readable JSON report: " + err.Error() + ")"
	case err == nil:
		ran := map[string]bool{}
		for _, r := range report.Results {
			ran[r.ID] = true
			if r.Outcome == playwright.OutcomeFailed || r.Outcome == playwright.OutcomeDidNotRun {
				verdict = "FAIL"
			}
		}
		for _, id := range plan.Shards[shard].IDs {
			if !ran[id] {
				verdict = "FAIL (a planned test has no result)"
			}
		}
		times := timing.File{Schema: timing.Schema, Splitter: playwright.Splitter, Step: rec.Task}
		if err := times.Record(playwright.TimingRun(report.Results, env.Now().UTC())); err != nil {
			return "", err
		}
		if err := timing.Write(filepath.Join(dir, playwrightTimes), times); err != nil {
			return "", err
		}
	}
	if rec.ExitCode != 0 {
		verdict = "FAIL"
	}
	encoded, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", err
	}
	return verdict, pwWrite(filepath.Join(dir, playwrightRecord), append(encoded, '\n'))
}

func refuseStalePlan(ctx context.Context, t playwrightTarget, file playwright.File, stdout io.Writer) (playwright.Listing, error) {
	if v, err := t.tests.Installed(ctx, t.dir); err != nil {
		return playwright.Listing{}, err
	} else if file.Version != "" && v != file.Version {
		return playwright.Listing{}, fmt.Errorf("this machine has Playwright %s and the plan was made with %s (fix: plan again here, or install the same version)", v, file.Version)
	}
	if file.Tree != nil {
		if same, err := file.Tree.Same(t.dir); err != nil {
			return playwright.Listing{}, err
		} else if !same && file.Plan.Changed != "" {
			return playwright.Listing{}, fmt.Errorf("the tree changed since a plan narrowed to the change since %s (fix: plan again on this tree)", short(file.Plan.Changed))
		} else if !same {
			fmt.Fprintf(stdout, "note     the tree changed since the plan\n")
		}
	}
	listing, err := t.tests.List(ctx, t.dir, file.Plan.Args)
	if err != nil {
		return playwright.Listing{}, err
	}
	if listing.Digest() == cmpOr(file.Suite, file.Plan.Digest) {
		return listing, listing.Of(file.Plan.IDs()).LeftOut()
	}
	if file.Plan.Changed != "" {
		return playwright.Listing{}, errors.New("this tree and environment list other tests than the plan, which holds only what a change reaches (fix: plan again here; a variable that makes tests must be set in the plan job too)")
	}
	planned := map[string]bool{}
	for _, id := range file.Plan.IDs() {
		planned[id] = true
	}
	var added []string
	for _, id := range listing.IDs() {
		if !planned[id] {
			added = append(added, id)
		}
		delete(planned, id)
	}
	var gone []string
	for id := range planned {
		gone = append(gone, id)
	}
	slices.Sort(gone)
	return playwright.Listing{}, fmt.Errorf("this tree and environment list other tests than the plan: %d added%s, %d gone%s (fix: plan again here; a variable that makes tests must be set in the plan job too)", len(added), firstOf(added), len(gone), firstOf(gone))
}

func clearReports(l playwright.Listing, blob bool, stdout io.Writer) error {
	if err := l.RemoveReports(); err != nil {
		return err
	}
	where := "vtc playwright check writes the whole suite with --junit and --summary, and with --reports these, from shards run with --blob"
	if blob {
		where = "vtc playwright check --reports writes it whole, from the blob report of every shard"
	}
	if note := l.ReportNote(where); note != "" {
		fmt.Fprintf(stdout, "reports  %s\n", note)
	}
	return nil
}

func copyReports(l playwright.Listing, dir string, stdout io.Writer) {
	for name, own := range map[string]string{"json": playwrightReport, "junit": playwrightJUnit} {
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, own)))
		if l.ReportPath(name) == "" || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil {
			err = l.WriteReport(name, raw)
		}
		if err != nil {
			fmt.Fprintf(stdout, "note     the %s report of the config: %v\n", name, err)
		}
	}
}

func firstOf(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return " (first: " + ids[0] + ")"
}

func cleanPlaywrightRecord(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	for _, f := range []string{playwrightRecord, playwrightReport, playwrightJUnit, playwrightLog, playwrightTimes, playwrightList, playwrightBlob} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func playwrightCheckCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := playwrightCheckForm
	fs := flagSet(c)
	junitOut := fs.String("junit", "", "")
	summaryOut := fs.String("summary", "", "")
	reportsToo := fs.Bool("reports", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) < 2 {
		return badUsage("playwright check takes a plan and the records of its shards: vtc playwright check <plan> <record...>")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Clean(env.pwPath(positional[0])))
	if err != nil {
		return err
	}
	file, err := playwright.ParseFile(data)
	if err != nil {
		return err
	}
	var inputs []playwright.ShardInput
	var reports, junits [][]byte
	blobs := map[string]string{}
	seen := map[int]bool{}
	for _, arg := range positional[1:] {
		dir := env.pwPath(arg)
		if filepath.Base(dir) == playwrightRecord {
			dir = filepath.Dir(dir)
		}
		rec, err := readShardRecord(dir)
		if err != nil {
			return err
		}
		switch {
		case rec.Plan != playwright.PlanID(data):
			return fmt.Errorf("record %s ran another plan (%s, not %s)", arg, rec.Plan, playwright.PlanID(data))
		case seen[rec.Shard]:
			return fmt.Errorf("shard %d has two records", rec.Shard)
		}
		seen[rec.Shard] = true
		if !rec.Empty {
			blobs[strconv.Itoa(rec.Shard)] = filepath.Join(dir, playwrightBlob)
		}
		report, err := os.ReadFile(filepath.Clean(filepath.Join(dir, playwrightReport)))
		if err != nil {
			return fmt.Errorf("record %s has no report: %w", arg, err)
		}
		reports = append(reports, report)
		if j, err := os.ReadFile(filepath.Clean(filepath.Join(dir, playwrightJUnit))); err == nil {
			junits = append(junits, j)
		}
		inputs = append(inputs, playwright.ShardInput{Name: strconv.Itoa(rec.Shard), Report: report, Wall: time.Duration(rec.WallMS) * time.Millisecond, ExitCode: rec.ExitCode})
	}
	var complete error
	for i := range file.Plan.Shards {
		if !seen[i] {
			complete = errors.Join(complete, fmt.Errorf("shard %d has no record", i))
		}
	}
	complete = errors.Join(complete, file.Plan.Check(reports))
	slices.SortFunc(inputs, func(a, b playwright.ShardInput) int { return strings.Compare(a.Name, b.Name) })
	summary, err := playwright.Summarize(inputs)
	if err != nil {
		return err
	}
	if *junitOut != "" && len(junits) > 0 {
		merged, err := playwright.MergeJUnit(junits)
		if err != nil {
			return err
		}
		if err := pwWrite(env.pwPath(*junitOut), merged); err != nil {
			return err
		}
	}
	md := summary.Markdown(complete)
	if *summaryOut != "" {
		if err := pwWrite(env.pwPath(*summaryOut), []byte(md)); err != nil {
			return err
		}
	}
	total := summary.Passed + summary.Flaky + summary.Failed + summary.Skipped + summary.DidNotRun
	fmt.Fprintf(stdout, "check    %s: %d passed, %d flaky, %d failed, %d skipped, %d did not run\n", file.Task, summary.Passed, summary.Flaky, summary.Failed, summary.Skipped, summary.DidNotRun)
	if complete != nil {
		fmt.Fprintf(stdout, "FAIL     %s\n", strings.ReplaceAll(complete.Error(), "\n", "; "))
	} else {
		fmt.Fprintf(stdout, "ok       every one of the %s ran exactly once\n", plural(total, "test"))
	}
	for _, r := range summary.Results {
		switch r.Outcome {
		case playwright.OutcomeFailed, playwright.OutcomeDidNotRun:
			fmt.Fprintf(stdout, "fail     %s (%s)\n", r.ID, r.Outcome)
		case playwright.OutcomeFlaky:
			fmt.Fprintf(stdout, "flaky    %s\n", r.ID)
		}
	}
	if *reportsToo {
		if err := joinReports(ctx, env, file, blobs, stdout); err != nil {
			return err
		}
	}
	if complete != nil || !summary.OK() {
		return errFailed
	}
	return nil
}

func joinReports(ctx context.Context, env Env, file playwright.File, blobs map[string]string, stdout io.Writer) error {
	if file.Config == "" {
		return badUsage("--reports: the config of the plan names no report to write, or names the blob reporter, or Playwright is older than 1.37")
	}
	for _, shard := range slices.Sorted(maps.Keys(blobs)) {
		if _, err := os.Stat(blobs[shard]); err != nil {
			return fmt.Errorf("--reports: shard %s left no blob report (fix: run every shard with vtc playwright test --blob, without replayed files)", shard)
		}
	}
	t, err := playwrightTask(env, file.Gate, file.Task)
	if err != nil {
		return err
	}
	var log bytes.Buffer
	config := filepath.Join(t.dir, filepath.FromSlash(file.Config))
	if err := playwright.MergeReports(ctx, t.dir, t.environ, config, filepath.Join(env.Dir, stateDir, "playwright-reports"), blobs, file.Reports, &log); err != nil {
		for _, f := range file.Reports {
			_ = os.Remove(filepath.Join(t.dir, filepath.FromSlash(f)))
		}
		return fmt.Errorf("--reports: %w\n%s", err, log.String())
	}
	fmt.Fprintf(stdout, "reports  %s, from %s\n", strings.Join(file.Reports, ", "), plural(len(blobs), "shard"))
	return nil
}

func readShardRecord(dir string) (shardRecord, error) {
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, playwrightRecord)))
	if err != nil {
		return shardRecord{}, fmt.Errorf("read record: %w", err)
	}
	var rec shardRecord
	if err := json.Unmarshal(data, &rec); err != nil || rec.Schema != recordSchema {
		return shardRecord{}, fmt.Errorf("%s is not a shard record of this version", filepath.Join(dir, playwrightRecord))
	}
	return rec, nil
}

func playwrightTimesCmd(env Env, args []string, stdout io.Writer) error {
	c := playwrightTimesForm
	fs := flagSet(c)
	out := fs.String("out", playwrightTimesFile, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) < 2 || positional[0] != "merge" {
		return badUsage("playwright times takes merge and the files to merge: vtc playwright times merge <file|record dir...>")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	var paths []string
	for _, arg := range positional[1:] {
		p := env.pwPath(arg)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			p = filepath.Join(p, playwrightTimes)
		}
		paths = append(paths, p)
	}
	merged, err := timing.Merge(paths...)
	if err != nil {
		return err
	}
	if err := timing.Write(env.pwPath(*out), merged); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "times    %s merged into %s\n", plural(len(merged.Units), "test"), env.pwPath(*out))
	return nil
}

func whyText(r playwright.Reach) string {
	count := map[string]int{}
	for _, t := range r.Listing.Tests {
		count[r.Why[filepath.Join(r.Listing.Root, filepath.FromSlash(t.File))]]++
	}
	reasons := make([]string, 0, len(count))
	for why := range count {
		reasons = append(reasons, why)
	}
	slices.Sort(reasons)
	var b strings.Builder
	for _, why := range reasons {
		fmt.Fprintf(&b, "\n  %s: %s", plural(count[why], "test"), why)
	}
	return b.String()
}
