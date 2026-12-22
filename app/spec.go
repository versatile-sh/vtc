package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/internal/split/spec"
	specsplit "github.com/versatile-sh/vtc/internal/splitter/spec"
	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const (
	specPlanFile    = ".vtc/spec-plan.json"
	specTimesFile   = ".vtc/spec-times.json"
	specShardDir    = ".vtc/spec"
	specRecordFile  = "record.json"
	specResultsFile = "results.json"
	specJUnitFile   = "junit.xml"
	specLogFile     = "log.txt"
	specTimesRecord = "times.json"
	specScriptFile  = "command.sh"
	specProgress    = "progress.ndjson"
	specLogTail     = 60
)

var specCommand = command{
	name: "spec", args: "plan|test|check|times ...", example: "vtc spec plan e2e --shards 4",
	summary: "Shard a split: spec or cypress task across CI machines: plan, run one shard, check, merge timings.",
	about: "vtc spec plan <task> --shards n   lists the specs, files or names, packs them into n shards by recorded time, and\n" +
		"writes the plan.\n" +
		"vtc spec test --plan <file> --shard <i>   runs the specs of shard i, from 0; writes its record.\n" +
		"vtc spec check <plan> <record...>   proves every spec ran exactly once and passed, and writes one JUnit file and\n" +
		"the Markdown summary.\n" +
		"vtc spec times merge <file|record dir...>   merges the timings of many shards for the next plan.\n" +
		"Flags: --gate, --cwd, --out, --times, --shards, --json, --plan, --shard, --max-failures, --earlier, --junit, --summary (see each form above).",
}

var (
	specPlanForm = command{name: "spec plan", options: []option{
		{[]string{"shards"}, "<n>", "the number of shards, one per machine or CI job"},
		{[]string{"out"}, "<file>", "where to write the plan (default " + specPlanFile + ")"},
		{[]string{"times"}, "<file>", "the timing file merged from earlier shards (default " + specTimesFile + ")"},
		{[]string{"failure-first"}, "[=false]", "the specs that failed or were flaky in their last recorded run go first in their shard (default true, or failure-first: false in vtc.yml): only the order changes, never which shard runs a spec"},
		{[]string{"json"}, "", "print the plan as JSON"},
		gateOption, cwdOption,
	}}
	specTestForm = command{name: "spec test", options: []option{
		{[]string{"plan"}, "<file>", "the plan file (default " + specPlanFile + ")"},
		{[]string{"shard"}, "<i>", "the shard to run, from 0"},
		{[]string{"max-failures"}, "<n>", "start no other spec once n of the shard failed, a flaky one not counted; 0 runs every spec (default max-failures of the split options, or 0)"},
		{[]string{"earlier"}, "<dir>", "the record of an earlier attempt at this shard: the specs that passed in it do not run again. Without a usable record there, as in a first attempt, the whole shard runs and the output says why"},
		{[]string{"out"}, "<dir>", "where to write the record (default " + specShardDir + "/<i>)"},
		cwdOption,
	}}
	specCheckForm = command{name: "spec check", options: []option{
		{[]string{"junit"}, "<file>", "write the JUnit XML of every shard as one file"},
		{[]string{"summary"}, "<file>", "write a Markdown summary, for example to $GITHUB_STEP_SUMMARY"},
		cwdOption,
	}}
	specTimesForm = command{name: "spec times", options: []option{
		{[]string{"out"}, "<file>", "where to write the merged file (default " + specTimesFile + ")"},
		cwdOption,
	}}
)

func specCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return helpError{specCommand}
	}
	switch args[0] {
	case "plan":
		return specPlanCmd(ctx, env, args[1:], stdout)
	case "test":
		return specTestCmd(ctx, env, args[1:], stdout)
	case "check":
		return specCheckCmd(env, args[1:], stdout)
	case "times":
		return specTimesCmd(env, args[1:], stdout)
	case "whole":
		return specWholeCmd(ctx, env, args[1:], stdout)
	case "collect":
		return specCollectCmd(env, args[1:], stdout, stderr)
	case "each":
		return specEachCmd(ctx, env, args[1:], stdout, stderr)
	case "cypress-driver":
		_, err := io.WriteString(stdout, spec.CypressDriver)
		return err
	case "-h", "--help", "help":
		return helpError{specCommand}
	}
	return badUsage(fmt.Sprintf("unknown spec command %q: use plan, test, check or times", args[0]))
}

func shellOutput(environ []string) func(map[string]string) spec.Shell {
	return func(vars map[string]string) spec.Shell {
		return func(ctx context.Context, dir, command string) ([]byte, error) {
			tmp, err := os.MkdirTemp(tempOf(environ), "vtc-list-")
			if err != nil {
				return nil, err
			}
			defer func() { _ = os.RemoveAll(tmp) }()
			log, results := filepath.Join(tmp, "log"), filepath.Join(tmp, "out")
			out := (local.Executor{Environ: environ}).Execute(ctx, port.Invocation{
				Step: port.Step{ID: "list", Run: []string{"{ " + command + "\n} > \"$VTC_RESULTS\""}, Env: vars},
				Dir:  dir, Log: log, Results: results, InheritTmp: true, AsWritten: true, Beside: true,
			})
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if out.Status != schema.StatusPassed {
				lines, _ := fs.Tail(log, 5)
				return nil, fmt.Errorf("exit %d: %s", out.ExitCode, strings.Join(lines, " | "))
			}
			return os.ReadFile(filepath.Clean(results))
		}
	}
}

func onDisk(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w (fix: check the permissions of that path and the free space of its disk)", err)
}

func specSplitter(env Env, step port.Step) (specsplit.Splitter, error) {
	sp, err := env.Registry.splitter(step.Split.By)
	if err != nil {
		return specsplit.Splitter{}, err
	}
	s, ok := sp.(specsplit.Splitter)
	if !ok {
		return specsplit.Splitter{}, badUsage(fmt.Sprintf("the splitter %q of this build is not one of specs (fix: use split: by: spec)", step.Split.By))
	}
	return s, nil
}

type specTarget struct {
	gate      string
	step      port.Step
	dir       string
	opts      spec.Options
	splitter  specsplit.Splitter
	planOrder bool
}

func specTask(env Env, gateName, id string) (specTarget, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return specTarget{}, err
	}
	g, err := pickGate(cfg, gateName)
	if err != nil {
		return specTarget{}, err
	}
	i := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == id })
	if i < 0 {
		return specTarget{}, codedUsage(codeUnknownTarget, fmt.Sprintf("no task %q in gate %s (fix: vtc ls lists the tasks)", id, g.Name))
	}
	s := g.Steps[i]
	if s.Split == nil || (s.Split.By != spec.Name && s.Split.By != spec.Cypress) {
		return specTarget{}, badUsage(fmt.Sprintf("task %q is not split by specs (fix: give it split: with by: spec or by: cypress)", id))
	}
	t := specTarget{gate: g.Name, step: s, dir: filepath.Join(env.Dir, s.Dir), planOrder: cfg.NoFailureFirst}
	if t.opts, err = specsplit.Options(s); err != nil {
		return specTarget{}, err
	}
	t.splitter, err = specSplitter(env, s)
	return t, err
}

func specPlanCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := specPlanForm
	flags := flagSet(c)
	shards := flags.Int("shards", 0, "")
	out := flags.String("out", specPlanFile, "")
	timesPath := flags.String("times", "", "")
	var failureFirst switchFlag
	flags.Var(&failureFirst, "failure-first", "")
	asJSON := flags.Bool("json", false, "")
	gate := flags.String("gate", "", "")
	cwd := flags.String("cwd", "", "")
	positional, err := parseArgs(c, flags, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return badUsage("spec plan takes one task (fix: vtc spec plan <task> --shards n)")
	}
	if *shards < 1 {
		return badUsage("--shards must be at least 1 (fix: --shards 4)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	t, err := specTask(env, *gate, positional[0])
	if err != nil {
		return err
	}
	files, err := t.splitter.List(ctx, env.Dir, t.step, t.opts)
	if err != nil {
		return err
	}
	in := spec.Input{Unit: t.opts.Unit, Specs: files, Count: *shards, Start: t.opts.Start, Default: t.opts.Default}
	source, err := specTimes(env, t, *timesPath, &in)
	if err != nil {
		return err
	}
	if !failureFirst.orElse(!t.planOrder) {
		in.Ended = nil
	}
	layout, err := spec.Build(in)
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	packed, err := spec.Pack(spec.Paths(files))
	if err != nil {
		return err
	}
	for _, s := range layout.Shards {
		if len(s.Specs) == 0 {
			continue
		}
		if _, err := t.opts.ShardCommand(t.splitter.Self, s.Specs, packed); err != nil {
			return fmt.Errorf("task %q: %w", t.step.ID, err)
		}
	}
	plan := spec.Plan{Schema: spec.PlanSchema, Splitter: t.step.Split.By, Gate: t.gate, Task: t.step.ID, Dir: filepath.ToSlash(t.step.Dir), Run: newPlanRun(env), VTC: Version,
		Options: t.step.Split.Options, ListingDigest: spec.Digest(files), Specs: layout.Specs, OverheadMS: in.Start.Milliseconds(),
		Method: layout.Method, Balanced: layout.Balanced, Notes: append([]string{}, layout.Notes...), Shards: layout.Shards}
	data, err := plan.Bytes()
	if err != nil {
		return err
	}
	path := env.pwPath(*out)
	if err := onDisk(pwWrite(path, data)); err != nil {
		return err
	}
	if *asJSON {
		_, err := stdout.Write(data)
		return err
	}
	fmt.Fprintf(stdout, "plan     %s: %s in %s (%s)\ntimes    %s\n", t.step.ID, plural(len(files), "spec"), plural(len(plan.Shards), "shard"), plan.Method, source)
	for _, n := range plan.Notes {
		fmt.Fprintf(stdout, "note     %s\n", n)
	}
	for _, s := range plan.Shards {
		if len(s.Specs) == 0 {
			fmt.Fprintf(stdout, "shard %d  no spec: the other shards hold them all\n", s.Index)
			continue
		}
		fmt.Fprintf(stdout, "shard %d  %s, estimate %s\n", s.Index, plural(len(s.Specs), "spec"), time.Duration(s.EstimateMS)*time.Millisecond)
	}
	fmt.Fprintf(stdout, "written  %s\n", path)
	return nil
}

func specTimes(env Env, t specTarget, path string, in *spec.Input) (string, error) {
	explicit := path != ""
	path = cmp.Or(path, specTimesFile)
	f, err := timing.Read(env.pwPath(path))
	foreign := err == nil && ((f.Splitter != "" && f.Splitter != t.step.Split.By) || (f.Step != "" && f.Step != t.step.ID))
	switch {
	case foreign && explicit:
		return "", badUsage(fmt.Sprintf("%s holds the times of task %q by %s, not of %q by %s (fix: keep one timing file per task, or remove this one)", path, f.Step, f.Splitter, t.step.ID, t.step.Split.By))
	case err == nil && !foreign:
		in.Times, in.Ended = map[string]time.Duration{}, map[string]string{}
		for _, s := range in.Specs {
			if d, ok := f.Estimate(s.Path); ok {
				in.Times[s.Path] = d
			}
			in.Ended[s.Path] = f.Ended(s.Path)
		}
		if d, ok := f.StartupCost(); ok && !t.opts.Timed {
			in.Start = d
		}
		return fmt.Sprintf("%s timed in %s", plural(len(in.Times), "spec"), path), nil
	case explicit || (err != nil && !errors.Is(err, os.ErrNotExist)):
		return "", fmt.Errorf("read timings: %w (fix: remove the file to start again, or pass --times with a good one)", err)
	}
	recorded, err := env.times().Load(t.step.ID, t.step.Split.By)
	if err != nil {
		return "", err
	}
	in.Times = recorded
	source := fmt.Sprintf("%s timed by local runs under .vtc/times", plural(len(recorded), "spec"))
	if foreign {
		source += fmt.Sprintf("; %s holds those of task %q by %s and is not used", path, f.Step, f.Splitter)
	}
	return source, nil
}

func specTestCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := specTestForm
	flags := flagSet(c)
	planPath := flags.String("plan", specPlanFile, "")
	shardText := flags.String("shard", "", "")
	maxFailures := flags.String("max-failures", "", "")
	earlier := flags.String("earlier", "", "")
	outDir := flags.String("out", "", "")
	cwd := flags.String("cwd", "", "")
	positional, err := parseArgs(c, flags, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("spec test takes no arguments (fix: vtc spec test --plan <file> --shard <i>)")
	}
	shard, err := strconv.Atoi(*shardText)
	if err != nil || shard < 0 {
		return badUsage("--shard takes the index of a shard, from 0 (fix: --shard 0)")
	}
	most, err := strconv.Atoi(cmp.Or(*maxFailures, "0"))
	if err != nil || most < 0 {
		return badUsage("--max-failures takes a number of specs (fix: --max-failures 1, or 0 to run every spec)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	plan, id, err := readSpecPlan(env, *planPath)
	if err != nil {
		return err
	}
	if shard >= len(plan.Shards) {
		return badUsage(fmt.Sprintf("--shard %d: the plan has %s, from 0 (fix: --shard 0 to %d)", shard, plural(len(plan.Shards), "shard"), len(plan.Shards)-1))
	}
	t, err := specTask(env, plan.Gate, plan.Task)
	if err != nil {
		return err
	}
	if *maxFailures != "" {
		if t.opts, err = t.opts.StopAfter(most); err != nil {
			return badUsage(fmt.Sprintf("task %q: %v", plan.Task, err))
		}
	}
	if err := refuseSpecPlan(ctx, env, t, plan); err != nil {
		return coded(codeShardRefused, fmt.Errorf("shard %d refused: %w", shard, err))
	}
	dir, err := filepath.Abs(env.pwPath(cmp.Or(*outDir, filepath.Join(specShardDir, strconv.Itoa(shard)))))
	if err != nil {
		return err
	}
	given := plan.Shards[shard].Specs
	rec := spec.Record{Schema: spec.RecordSchema, Plan: id, Run: plan.Run, Task: plan.Task, Splitter: plan.Splitter, Shard: shard, Of: len(plan.Shards),
		ListingDigest: plan.ListingDigest, Empty: len(given) == 0, Attempt: runAttempt(env)}
	var before earlierAttempt
	if *earlier != "" {
		note := ""
		if before, note, err = readEarlier(ctx, env, *earlier, dir, plan, &rec); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "earlier  %s\n", note)
	}
	if err := cleanSpecRecord(dir); err != nil {
		return err
	}
	got, err := specShard(ctx, env, t, plan, before, dir, &rec)
	if err != nil {
		return err
	}
	return tellSpecShard(stdout, dir, got, rec, len(given))
}

func specShard(ctx context.Context, env Env, t specTarget, plan spec.Plan, before earlierAttempt, dir string, rec *spec.Record) (spec.Results, error) {
	var err error
	if before.passed, err = before.passed.CopyMedia(before.dir, dir); err != nil {
		return spec.Results{}, onDisk(err)
	}
	given, progress := plan.Shards[rec.Shard].Specs, filepath.Join(dir, specProgress)
	lines := []spec.ProgressLine{spec.ProgressStart(env.Now(), plan.Splitter, rec.Shard, rec.Of, len(given))}
	for _, s := range before.passed.Specs {
		lines = append(lines, s.Progress(env.Now()))
	}
	if err := onDisk(spec.Tell(progress, lines...)); err != nil {
		return spec.Results{}, err
	}
	passed := before.passed.Paths()
	left := slices.DeleteFunc(slices.Clone(given), func(p string) bool { return slices.Contains(passed, p) })
	var got spec.Results
	if err = runSpecShard(ctx, env, t, plan, left, dir, rec); err == nil {
		got, err = recordSpecShard(env, dir, t.opts.Unit, plan, before, rec)
	}
	told, readErr := os.ReadFile(filepath.Clean(progress))
	end := append(got.Untold(told, env.Now(), given), spec.ProgressEnd(env.Now(), err == nil && rec.ExitCode == 0))
	return got, errors.Join(err, onDisk(readErr), onDisk(spec.Tell(progress, end...)))
}

func tellSpecShard(stdout io.Writer, dir string, got spec.Results, rec spec.Record, given int) error {
	why := slices.Clone(got.Problems)
	if got.NotRun != nil {
		why = append(why, got.NotRun.String())
	}
	verdict := strings.Join(why, "; ")
	if verdict != "" || rec.ExitCode != 0 {
		lines, _ := fs.Tail(filepath.Join(dir, specLogFile), specLogTail)
		for _, l := range lines {
			fmt.Fprintf(stdout, "| %s\n", l)
		}
	}
	state := "PASS"
	switch {
	case verdict != "":
		state = "FAIL (" + verdict + ")"
	case rec.ExitCode != 0:
		state = "FAIL"
	}
	fmt.Fprintf(stdout, "shard %d of %d: %s in %s, %s; record %s\n", rec.Shard, rec.Of, state, textDuration(rec.WallMS), plural(given, "spec"), dir)
	if state != "PASS" {
		return errFailed
	}
	return nil
}

func readSpecPlan(env Env, path string) (spec.Plan, string, error) {
	data, err := os.ReadFile(filepath.Clean(env.pwPath(path)))
	if err != nil {
		return spec.Plan{}, "", fmt.Errorf("read the plan: %w (fix: write it with vtc spec plan <task> --shards n)", err)
	}
	plan, err := spec.ParsePlan(data)
	if err != nil {
		return spec.Plan{}, "", fmt.Errorf("%s: %w", path, err)
	}
	return plan, spec.PlanID(data), nil
}

func refuseSpecPlan(ctx context.Context, env Env, t specTarget, plan spec.Plan) error {
	if plan.VTC != Version {
		return fmt.Errorf("this vtc is %s and the plan was made by %s (fix: run one build of vtc on every job)", Version, plan.VTC)
	}
	if plan.Splitter != t.step.Split.By || plan.Dir != filepath.ToSlash(t.step.Dir) || !maps.EqualFunc(plan.Options, t.step.Split.Options, slices.Equal) {
		return fmt.Errorf("the split of task %q in vtc.yml is not the one the plan was made with (fix: check out the planned commit, or plan again)", plan.Task)
	}
	files, err := t.splitter.List(ctx, env.Dir, t.step, t.opts)
	if err != nil {
		return err
	}
	if spec.Digest(files) == plan.ListingDigest {
		return nil
	}
	here := spec.Paths(files)
	var added, gone []string
	for _, p := range here {
		if !slices.ContainsFunc(plan.Specs, func(s spec.PlannedSpec) bool { return s.Path == p }) {
			added = append(added, p)
		}
	}
	for _, s := range plan.Specs {
		if !slices.Contains(here, s.Path) {
			gone = append(gone, s.Path)
		}
	}
	return fmt.Errorf("this tree has other specs than the plan: %d added%s, %d gone%s (fix: check out the planned commit, or plan again)", len(added), firstOf(added), len(gone), firstOf(gone))
}

func cleanSpecRecord(dir string) error {
	if err := onDisk(os.MkdirAll(dir, 0o750)); err != nil {
		return err
	}
	for _, f := range []string{specRecordFile, specResultsFile, spec.MediaDir, specJUnitFile, specLogFile, specTimesRecord, specScriptFile, specProgress} {
		if err := onDisk(os.RemoveAll(filepath.Join(dir, f))); err != nil {
			return err
		}
	}
	return nil
}

func runSpecShard(ctx context.Context, env Env, t specTarget, plan spec.Plan, left []string, dir string, rec *spec.Record) error {
	if len(left) == 0 {
		data, err := spec.Results{Runner: rec.Splitter, Specs: []spec.SpecResult{}}.Bytes()
		if err != nil {
			return err
		}
		return onDisk(pwWrite(filepath.Join(dir, specResultsFile), data))
	}
	ex, ok := env.Registry.Executors["local"]
	if !ok {
		return errors.New("no local executor in this build (fix: use a released vtc)")
	}
	packed, err := spec.Pack(plan.Listed())
	if err != nil {
		return err
	}
	run, err := t.opts.ShardCommand(t.splitter.Self, left, packed)
	if err != nil {
		return err
	}
	if len(run) > scriptLimit {
		script := filepath.Join(dir, specScriptFile)
		if err := onDisk(pwWrite(script, []byte(run+"\n"))); err != nil {
			return err
		}
		run = "sh " + spec.Quote(script)
	}
	step := t.step
	step.Run, step.Env = []string{run}, maps.Clone(step.Env)
	if step.Env == nil {
		step.Env = map[string]string{}
	}
	step.Env[spec.ProgressEnv] = filepath.Join(dir, specProgress)
	start := env.Now()
	out := ex.Execute(ctx, port.Invocation{Step: step, Dir: t.dir, Log: filepath.Join(dir, specLogFile), Results: filepath.Join(dir, specResultsFile), InheritTmp: true, AsWritten: true, Beside: true})
	if err := ctx.Err(); err != nil {
		return err
	}
	rec.WallMS, rec.ExitCode = env.Now().Sub(start).Milliseconds(), out.ExitCode
	if out.Status != schema.StatusPassed && out.ExitCode == 0 {
		rec.ExitCode = ExitFail
	}
	return nil
}

func recordSpecShard(env Env, dir, unit string, plan spec.Plan, before earlierAttempt, rec *spec.Record) (spec.Results, error) {
	path := filepath.Join(dir, specResultsFile)
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return spec.Results{}, onDisk(err)
	}
	ran, err := spec.ReadResults(raw)
	if err != nil {
		ran = spec.Broken(rec.Splitter, err)
	}
	got := ran.Join(before.passed)
	got.Shard, got.Of, rec.RunnerVersion = &rec.Shard, &rec.Of, got.RunnerVersion
	if got.NotRun != nil {
		got.NotRun.SavedMS = plan.Recorded(got.NotRun.Specs)
	}
	data, err := got.Bytes()
	if err != nil {
		return got, err
	}
	rec.ResultsSHA256 = spec.SHA256(data)
	if err := onDisk(pwWrite(path, data)); err != nil {
		return got, err
	}
	junit, err := spec.JUnit(rec.Task, unit, got.Specs)
	if err != nil {
		return got, err
	}
	if err := onDisk(pwWrite(filepath.Join(dir, specJUnitFile), junit)); err != nil {
		return got, err
	}
	if err := writeSpecTimes(env, dir, ran, before.times, *rec); err != nil {
		return got, err
	}
	if len(got.Problems) > 0 && rec.ExitCode == 0 {
		rec.ExitCode = ExitFail
	}
	if data, err = rec.Bytes(); err != nil {
		return got, err
	}
	return got, onDisk(pwWrite(filepath.Join(dir, specRecordFile), data))
}

func writeSpecTimes(env Env, dir string, ran spec.Results, before timing.File, rec spec.Record) error {
	at := env.Now().UTC()
	times := timing.File{Schema: timing.Schema, Splitter: rec.Splitter, Step: rec.Task}
	run := ran.TimingRun(at)
	for _, s := range ran.Specs {
		if !s.Failed() && before.Ended(s.Path) == timing.Failed {
			run.Ended[s.Path] = timing.Flaky
		}
	}
	if err := times.Record(run); err != nil {
		return err
	}
	if start := rec.WallMS - ran.Took().Milliseconds(); rec.ExitCode == 0 && len(ran.Specs) > 0 && len(run.Units) == len(ran.Specs) && start >= 0 {
		times.Startup = []timing.Sample{{Milliseconds: start, At: at, Pass: true}}
	}
	times, err := timing.MergeFiles(before, times)
	if err != nil {
		return err
	}
	return onDisk(timing.Write(filepath.Join(dir, specTimesRecord), times))
}

func specCheckCmd(env Env, args []string, stdout io.Writer) error {
	c := specCheckForm
	flags := flagSet(c)
	junitOut := flags.String("junit", "", "")
	summaryOut := flags.String("summary", "", "")
	cwd := flags.String("cwd", "", "")
	positional, err := parseArgs(c, flags, args)
	if err != nil {
		return err
	}
	if len(positional) < 2 {
		return badUsage("spec check takes a plan and the records of its shards (fix: vtc spec check <plan> <record...>)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	plan, id, err := readSpecPlan(env, positional[0])
	if err != nil {
		return err
	}
	inputs := make([]spec.ShardInput, 0, len(positional)-1)
	for _, arg := range positional[1:] {
		inputs = append(inputs, readSpecRecord(env, arg))
	}
	v := plan.Check(id, inputs)
	if *junitOut != "" {
		merged, err := spec.JUnit(plan.Task, plan.Unit(), v.Specs)
		if err != nil {
			return err
		}
		if err := onDisk(pwWrite(env.pwPath(*junitOut), merged)); err != nil {
			return err
		}
	}
	if *summaryOut != "" {
		if err := onDisk(pwWrite(env.pwPath(*summaryOut), []byte(v.Markdown()))); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "check    %s: %s, %d passed, %d failed, %d skipped, %d flaky\n", v.Task, plural(len(v.Specs), "spec"), v.Passed, v.Failed, v.Skipped, v.Flaky)
	for _, why := range v.Incomplete {
		fmt.Fprintf(stdout, "FAIL     %s\n", why)
	}
	if len(v.Incomplete) == 0 {
		fmt.Fprintf(stdout, "ok       every one of the %s ran exactly once\n", plural(v.Planned, "spec"))
	}
	for _, line := range v.Earlier() {
		fmt.Fprintf(stdout, "earlier  %s\n", line)
	}
	for _, why := range slices.Concat(v.Failures, v.Over) {
		fmt.Fprintf(stdout, "FAIL     %s\n", why)
	}
	for _, why := range v.Within {
		fmt.Fprintf(stdout, "allowed  %s\n", why)
	}
	failed, flaky := v.Lines()
	for _, l := range failed {
		fmt.Fprintf(stdout, "fail     %s\n", l)
	}
	for _, l := range flaky {
		fmt.Fprintf(stdout, "flaky    %s\n", l)
	}
	if !v.OK() {
		return errFailed
	}
	return nil
}

func specRecordDir(env Env, arg string) string {
	dir := env.pwPath(arg)
	if filepath.Base(dir) == specRecordFile {
		return filepath.Dir(dir)
	}
	return dir
}

func readSpecRecord(env Env, arg string) spec.ShardInput {
	in, dir := spec.ShardInput{Name: arg}, specRecordDir(env, arg)
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, specRecordFile)))
	if err != nil {
		in.Err = fmt.Errorf("%w (fix: read the log of its job; the shard stopped before it wrote its record)", err)
		return in
	}
	if in.Record, in.Err = spec.ParseRecord(data); in.Err != nil {
		return in
	}
	in.Results, err = os.ReadFile(filepath.Clean(filepath.Join(dir, specResultsFile)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		in.Err = onDisk(err)
	}
	return in
}

func specTimesCmd(env Env, args []string, stdout io.Writer) error {
	c := specTimesForm
	flags := flagSet(c)
	out := flags.String("out", specTimesFile, "")
	cwd := flags.String("cwd", "", "")
	positional, err := parseArgs(c, flags, args)
	if err != nil {
		return err
	}
	if len(positional) < 2 || positional[0] != "merge" {
		return badUsage("spec times takes merge and the files to merge (fix: vtc spec times merge <file|record dir...>)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	paths := make([]string, 0, len(positional)-1)
	for _, arg := range positional[1:] {
		p := env.pwPath(arg)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			p = filepath.Join(p, specTimesRecord)
			if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(stdout, "times    %s holds no %s, as when its shard stopped before the end\n", arg, specTimesRecord)
				continue
			}
		}
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return fmt.Errorf("merge timings: no folder holds a %s (fix: give the folders that vtc spec test wrote)", specTimesRecord)
	}
	merged, err := timing.Merge(paths...)
	if err != nil {
		return fmt.Errorf("merge timings: %w (fix: merge only the files of one task and one splitter; remove an old file to start again)", err)
	}
	if err := onDisk(timing.Write(env.pwPath(*out), merged)); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "times    %s merged into %s\n", plural(len(merged.Units), "spec"), env.pwPath(*out))
	return nil
}

func specWholeCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	var given map[string][]string
	if len(args) != 2 || json.Unmarshal([]byte(args[1]), &given) != nil {
		return badUsage("spec whole is called by vtc run --serial (fix: call that)")
	}
	step := port.Step{ID: args[0], Split: &port.Split{By: args[0], Options: given}}
	o, err := specsplit.Options(step)
	if err != nil {
		return err
	}
	sp, err := specSplitter(env, step)
	if err != nil {
		return err
	}
	files, err := sp.List(ctx, env.Dir, step, o)
	if err != nil {
		return err
	}
	run, err := o.ShardCommand(sp.Self, spec.Paths(files), nil)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, run+"\n")
	return err
}

func specCollectCmd(env Env, args []string, stdout, stderr io.Writer) error {
	path, _ := env.lookup("VTC_RESULTS")
	if len(args) < 4 || path == "" {
		return badUsage("spec collect is called by the shards of a spec split (fix: run them with vtc run or vtc spec test)")
	}
	o, planned, listed, err := shardSpecs(args[0], args[1], args[3:])
	if err != nil {
		return err
	}
	got, err := o.Collect(env.Dir, args[2], filepath.Dir(path), planned, listed)
	if err != nil {
		return err
	}
	return tellSpecs(got, stdout, stderr)
}

func shardSpecs(by, encoded string, words []string) (o spec.Options, planned, listed []string, err error) {
	planned, listed = words, words
	if i := slices.Index(words, spec.ListingMark); i >= 0 {
		if listed, err = spec.Unpack(words[i+1:]); err != nil {
			return o, nil, nil, err
		}
		planned = words[:i]
	}
	o, err = spec.Collector(by, encoded)
	return o, planned, listed, err
}

func specEachCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	if len(args) < 3 {
		return badUsage("spec each is called by the shards of a split with process: spec (fix: run them with vtc run or vtc spec test)")
	}
	o, planned, listed, err := shardSpecs(args[0], args[1], args[2:])
	if err != nil {
		return err
	}
	progress, _ := env.lookup(spec.ProgressEnv)
	tell := func(line spec.ProgressLine) {
		if progress == "" {
			return
		}
		if err := spec.Tell(progress, line); err != nil {
			fmt.Fprintf(stderr, "vtc: %v\n", err)
		}
	}
	all, failed := spec.Results{Runner: args[0], Specs: []spec.SpecResult{}}, 0
	for i, path := range planned {
		if o.MaxFailures > 0 && failed >= o.MaxFailures {
			all.NotRun = spec.StoppedAfter(failed, planned[i:])
			break
		}
		fmt.Fprintf(stderr, "vtc: spec %d of %d: %s\n", i+1, len(planned), path)
		tell(spec.ProgressRunning(env.Now(), path))
		got, err := runOneSpec(ctx, env, o, path, listed, stderr)
		if err != nil {
			return err
		}
		for _, s := range got.Specs {
			tell(s.Progress(env.Now()))
		}
		if got.Failed() {
			failed++
		}
		all.Specs, all.Problems = append(all.Specs, got.Specs...), append(all.Problems, got.Problems...)
	}
	return tellSpecs(all, stdout, stderr)
}

func runOneSpec(ctx context.Context, env Env, o spec.Options, path string, listed []string, log io.Writer) (spec.Results, error) {
	results, err := os.MkdirTemp(tempOf(env.Environ), "vtc-spec-")
	if err != nil {
		return spec.Results{}, onDisk(err)
	}
	defer func() { _ = os.RemoveAll(results) }()
	cmd := exec.CommandContext(ctx, "sh")
	cmd.Args = append(cmd.Args, "-c", o.SpecCommand(results, path))
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = env.Dir, env.Environ, log, log
	start := env.Now().UTC()
	err = trace.Run(ctx, cmd)
	end := env.Now().UTC()
	if ctx.Err() != nil {
		return spec.Results{}, ctx.Err()
	}
	failure := ""
	if exit := new(exec.ExitError); errors.As(err, &exit) {
		failure = exit.String()
	} else if err != nil {
		return spec.Results{}, fmt.Errorf("run the command of %s: %w (fix: install sh)", path, err)
	}
	got, err := o.CollectOne(env.Dir, results, path, failure, listed)
	for i := range got.Specs {
		took := end.Sub(start).Milliseconds()
		got.Specs[i].MS, got.Specs[i].StartedAt, got.Specs[i].EndedAt = &took, &start, &end
	}
	return got, err
}

func tellSpecs(got spec.Results, stdout, stderr io.Writer) error {
	data, err := got.Bytes()
	if err != nil {
		return err
	}
	if _, err := stdout.Write(data); err != nil {
		return err
	}
	for _, p := range got.Problems {
		fmt.Fprintf(stderr, "vtc: %s\n", p)
	}
	if got.NotRun != nil {
		fmt.Fprintf(stderr, "vtc: %s\n", got.NotRun)
	}
	if got.Failed() {
		return errFailed
	}
	return nil
}
