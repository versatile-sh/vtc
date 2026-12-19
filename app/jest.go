package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/jest"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/port"
)

const (
	jestTimesFile  = ".vtc/jest-times.json"
	jestShardDir   = ".vtc/jest"
	jestRecordName = "record.json"
	jestPlanFile   = "plan.json"
	jestLog        = "log.txt"
	jestTimesName  = "times.json"
)

var jestCommand = command{
	name: "jest", args: "run|check|times ...",
	summary: "Shard a Jest suite by recorded time, on one machine or across CI jobs.",
	about: "vtc jest run (--workers k | --shard i/n) [--times <file>] [--level file|test] [--cut-start <duration>] [--out <dir>]\n" +
		"    [--junit <file>] [--summary <file>] [--cwd <dir>] [-- <jest flags>]\n" +
		"    plans k shards, or shard i of n (1-based, like Jest's own --shard). --workers runs every shard on this\n" +
		"    machine and then checks them. Jest flags go after --; vtc sets --shard, --json, --outputFile,\n" +
		"    --listTests, --runTestsByPath and --testNamePattern itself. --shard at file level runs one Jest process\n" +
		"    whose testSequencer asks vtc for its files (unless you pass --testSequencer).\n" +
		"vtc jest check <record dir...> [--junit <file>] [--summary <file>] [--cwd <dir>]\n" +
		"    proves every planned file ran exactly once and merges the JUnit and the Markdown summary.\n" +
		"vtc jest times merge <file|record dir...> [--out <file>] [--cwd <dir>]\n" +
		"    merges the timings of many shards for the next plan.",
	options: []option{cwdOption},
}

var (
	jestRunForm = command{name: "jest run", options: []option{
		{[]string{"workers"}, "<k>", "plan k shards and run all of them on this machine"},
		{[]string{"shard"}, "<i/n>", "run only shard i of a plan of n (1 <= i <= n)"},
		{[]string{"times"}, "<file>", "timing file from earlier runs (default " + jestTimesFile + "; a missing default is no times)"},
		{[]string{"level"}, "<file|test>", "how finely a file may be cut across shards (default file; test is opt in)"},
		{[]string{"cut-start"}, "<duration>", "the wall a cut must save beyond starting its groups' Jest processes (default 1s)"},
		{[]string{"out"}, "<dir>", "where to write shard records (default " + jestShardDir + "/<i>)"},
		{[]string{"junit"}, "<file>", "merge jest-junit XML here; the project must have jest-junit installed"},
		{[]string{"summary"}, "<file>", "write a Markdown summary"},
		{[]string{"all"}, "", "run every test file, which is the default; refuses --affected, --since and --base"},
		{[]string{"affected"}, "", "run only the test files the change since the default branch reaches; refused when the run cannot be narrowed at all"},
		baseOption, sinceOption,
		cwdOption,
	}}
	jestCheckForm = command{name: "jest check", options: []option{
		{[]string{"junit"}, "<file>", "write the merged JUnit XML"},
		{[]string{"summary"}, "<file>", "write a Markdown summary"},
		cwdOption,
	}}
	jestTimesForm = command{name: "jest times", options: []option{
		{[]string{"out"}, "<file>", "where to write the merged file (default " + jestTimesFile + ")"},
		cwdOption,
	}}
)

var jestReserved = []string{
	"--shard", "--json", "--outputFile", "--listTests", "--runTestsByPath",
	"--testNamePattern", "-t", "--findRelatedTests", "--onlyChanged", "-o", "--changedSince",
}

type jestRecord struct {
	Schema      int    `json:"schema"`
	Plan        string `json:"plan"`
	Shard       int    `json:"shard"`
	Of          int    `json:"of"`
	Invocations int    `json:"invocations"`
	ExitCodes   []int  `json:"exit_codes"`
	WallMS      int64  `json:"wall_ms"`
	UserMS      int64  `json:"user_ms"`
	SysMS       int64  `json:"sys_ms"`
	PeakRSSKiB  int64  `json:"peak_rss_kib"`
	Empty       bool   `json:"empty"`
}

func jestCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return helpError{jestCommand}
	}
	switch args[0] {
	case "run":
		return jestRunCmd(ctx, env, args[1:], stdout)
	case "check":
		return jestCheckCmd(env, args[1:], stdout)
	case "times":
		return jestTimesCmd(env, args[1:], stdout)
	case "assign":
		return jestAssignCmd(ctx, env, args[1:], stdout)
	case "-h", "--help", "help":
		return helpError{jestCommand}
	}
	return badUsage(fmt.Sprintf("unknown jest command %q: use run, check or times", args[0]))
}

func jestRunCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	flags, jestArgs := splitDashDash(args)
	c := jestRunForm
	fs := flagSet(c)
	workersText := fs.String("workers", "", "")
	shardText := fs.String("shard", "", "")
	timesPath := fs.String("times", "", "")
	level := fs.String("level", "", "")
	cutStart := fs.Duration("cut-start", jest.DefaultStart, "")
	outDir := fs.String("out", jestShardDir, "")
	junitOut := fs.String("junit", "", "")
	summaryOut := fs.String("summary", "", "")
	cwd := fs.String("cwd", "", "")
	var affected, all bool
	var base string
	fs.BoolVar(&all, "all", false, "")
	fs.BoolVar(&affected, "affected", false, "")
	fs.StringVar(&base, "base", "", "")
	fs.Var(sinceValue{base: &base, affected: &affected}, "since", "")
	positional, err := parseArgs(c, fs, flags)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("jest run takes no arguments; pass Jest flags after --")
	}
	if *workersText != "" && *shardText != "" {
		return badUsage("jest run takes one of --workers k or --shard i/n, not both")
	}
	if base != "" && !affected {
		return badUsage("jest run --base needs --affected")
	}
	if all && affected {
		return badUsage("jest run --all runs every test file: drop --affected, --since or --base")
	}
	if affected && *workersText != "" {
		return badUsage("jest run --affected runs one Jest process per shard: use --shard i/n, or neither")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	if affected && *shardText == "" {
		*shardText = "1/1"
	}
	if *workersText == "" && *shardText == "" {
		*workersText = "1"
	}
	workers, shard, count, err := jestRunShape(*workersText, *shardText)
	if err != nil {
		return err
	}
	if *level == "" {
		*level = jest.LevelFile
	}
	if *level != jest.LevelFile && *level != jest.LevelTest {
		return badUsage(fmt.Sprintf("--level %q: use file or test", *level))
	}
	if *junitOut != "" && jestHasFlag(jestArgs, "--reporters") {
		return badUsage("jest run --junit sets --reporters itself; drop --reporters")
	}
	if err := screenJestArgs(jestArgs); err != nil {
		return err
	}
	times, source, err := loadJestTimes(env, *timesPath)
	if err != nil {
		return err
	}
	runArgs := slices.Clone(jestArgs)
	if *junitOut != "" {
		runArgs = append(runArgs, "--reporters=default", "--reporters=jest-junit")
	}
	tests, err := jest.New(jest.Exec())
	if err != nil {
		return err
	}
	if workers == 1 && shard == 0 && *level == jest.LevelFile {
		fmt.Fprintf(stdout, "times    %s\n", source)
		start := env.Now()
		dir, err := runJestWhole(ctx, env, runArgs, times, filepath.Join(env.pwPath(*outDir), "1"), *junitOut != "", *level, stdout)
		if err != nil {
			return err
		}
		return emitJestCheck(env, []string{dir}, *junitOut, *summaryOut, stdout, env.Now().Sub(start), true, *timesPath, *level)
	}
	oneProcess := shard != 0 && env.Exe != "" && !jestHasFlag(runArgs, "--testSequencer") && !jest.ConfiguresSequencer(env.Dir, runArgs)
	if affected && !(oneProcess && *level == jest.LevelFile) {
		return badUsage("jest run --affected needs the vtc sequencer at --level file: drop --level test, --testSequencer and the configured testSequencer")
	}
	if oneProcess {
		change := jestChange{affected: affected}
		if affected {
			if change.changed, change.unknown, err = jestChanges(ctx, env, base); err != nil {
				return err
			}
		}
		fmt.Fprintf(stdout, "times    %s\n", source)
		dir := filepath.Join(env.pwPath(*outDir), strconv.Itoa(shard))
		opts := jest.Options{Dir: env.Dir, Args: runArgs, Times: times, Count: count, Level: *level, Start: *cutStart}
		if *level == jest.LevelTest {
			opts.Workers = jestWorkers(runArgs)
		}
		if err := runJestShardInJest(ctx, env, opts, shard, dir, *junitOut != "", change, stdout); err != nil {
			return jestArgUsage(err)
		}
		return finishJestShard(env, dir, stdout)
	}
	if workers > 1 && !jestHasFlag(runArgs, "--maxWorkers") {
		runArgs = append(runArgs, fmt.Sprintf("--maxWorkers=%d", max(1, env.CPUs/workers)))
	}
	plan, err := tests.Plan(ctx, jest.Options{Dir: env.Dir, Args: runArgs, Times: times, Count: count, Level: *level, Start: *cutStart})
	if err != nil {
		return jestArgUsage(err)
	}
	fmt.Fprintf(stdout, "times    %s\n", source)
	fmt.Fprintf(stdout, "plan     %s in %s\n", plural(len(plan.Files), "file"), plural(len(plan.Shards), "shard"))
	for _, note := range plan.Notes {
		fmt.Fprintf(stdout, "note     %s\n", note)
	}
	for _, shardPlan := range plan.Shards {
		fmt.Fprintf(stdout, "shard %d  estimate %s\n", shardPlan.Index, shardPlan.Cost.Round(time.Millisecond))
	}
	root := env.pwPath(*outDir)
	if shard != 0 {
		if err := runJestShards(ctx, env, plan, root, shard, *junitOut != "", *level); err != nil {
			return err
		}
		return finishJestShard(env, filepath.Join(root, strconv.Itoa(shard)), stdout)
	}
	start := env.Now()
	if err := runJestShards(ctx, env, plan, root, 0, *junitOut != "", *level); err != nil {
		return err
	}
	wall := env.Now().Sub(start)
	dirs := make([]string, len(plan.Shards))
	for i := range plan.Shards {
		dirs[i] = filepath.Join(root, strconv.Itoa(i+1))
	}
	return emitJestCheck(env, dirs, *junitOut, *summaryOut, stdout, wall, true, *timesPath, *level)
}

func jestRunShape(workersText, shardText string) (workers, shard, count int, err error) {
	if shardText == "" {
		workers, err = strconv.Atoi(workersText)
		if err != nil || workers < 1 {
			return 0, 0, 0, badUsage("--workers must be a whole number of at least 1")
		}
		return workers, 0, workers, nil
	}
	shard, count, err = parseJestShard(shardText)
	return 0, shard, count, err
}

func parseJestShard(text string) (int, int, error) {
	left, right, ok := strings.Cut(text, "/")
	if !ok {
		return 0, 0, badUsage(fmt.Sprintf("--shard %q: use i/n with 1 <= i <= n", text))
	}
	i, errI := strconv.Atoi(left)
	n, errN := strconv.Atoi(right)
	if errI != nil || errN != nil || n < 1 || i < 1 || i > n {
		return 0, 0, badUsage(fmt.Sprintf("--shard %q: use i/n with 1 <= i <= n", text))
	}
	return i, n, nil
}

func splitDashDash(args []string) ([]string, []string) {
	for i, arg := range args {
		if arg == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func jestFlagName(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	return name
}

func jestHasFlag(args []string, name string) bool {
	for _, arg := range args {
		if jestFlagName(arg) == name {
			return true
		}
	}
	return false
}

func screenJestArgs(args []string) error {
	for _, arg := range args {
		switch {
		case !strings.HasPrefix(arg, "-"):
			return badUsage(fmt.Sprintf("%q is not a flag; pass flags only, as --flag=value", arg))
		case strings.ContainsAny(arg, "\r\n"):
			return badUsage("line break in a flag")
		}
		name := jestFlagName(arg)
		for _, reserved := range jestReserved {
			if name == reserved {
				return badUsage(fmt.Sprintf("vtc sets %s itself", reserved))
			}
		}
	}
	return nil
}

func jestArgUsage(err error) error {
	if err == nil || !errors.Is(err, jest.ErrInvalidInput) {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, "vtc sets") || strings.Contains(msg, "not a flag") || strings.Contains(msg, "line break") {
		return badUsage(msg)
	}
	return err
}

func loadJestTimes(env Env, path string) (timing.File, string, error) {
	explicit := path != ""
	if !explicit {
		path = jestTimesFile
	}
	f, err := timing.Read(env.pwPath(path))
	switch {
	case err == nil:
		return f, fmt.Sprintf("%s timed in %s", plural(jestTimedFiles(f), "file"), path), nil
	case explicit || !errors.Is(err, os.ErrNotExist):
		return timing.File{}, "", fmt.Errorf("read timings: %w", err)
	}
	return timing.File{}, fmt.Sprintf("%s timed in %s", plural(0, "file"), path), nil
}

func jestTimedFiles(f timing.File) int {
	n := 0
	for id := range f.Units {
		if !strings.Contains(id, jest.Sep) {
			n++
		}
	}
	return n
}

func jestPlanIdentity(plan jest.Plan) (string, []byte, error) {
	plan.Dir = ""
	data, err := json.Marshal(plan)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), data, nil
}

func runJestShards(ctx context.Context, env Env, plan jest.Plan, root string, only int, junit bool, level string) error {
	id, raw, err := jestPlanIdentity(plan)
	if err != nil {
		return err
	}
	var shards []jest.Shard
	for _, shard := range plan.Shards {
		if only == 0 || shard.Index == only {
			shards = append(shards, shard)
		}
	}
	errCh := make(chan error, len(shards))
	var wg sync.WaitGroup
	for _, shard := range shards {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errCh <- runJestShard(ctx, env, plan, shard, filepath.Join(root, strconv.Itoa(shard.Index)), id, raw, junit, level)
		}()
	}
	wg.Wait()
	close(errCh)
	var joined error
	for err := range errCh {
		joined = errors.Join(joined, err)
	}
	return joined
}

func runJestShard(ctx context.Context, env Env, plan jest.Plan, shard jest.Shard, dir, planID string, planJSON []byte, junit bool, level string) error {
	if err := cleanJestRecord(dir); err != nil {
		return err
	}
	invocations := shard.Invocations()
	argvs := make([][]string, len(invocations))
	for i := range invocations {
		argv, err := plan.Command(shard.Index, i, filepath.Join(dir, fmt.Sprintf("report-%d.json", i)))
		if err != nil {
			return err
		}
		argvs[i] = argv
	}
	rec := jestRecord{Schema: recordSchema, Plan: planID, Shard: shard.Index, Of: shard.Count, Invocations: len(invocations), Empty: len(invocations) == 0}
	reports, err := executeJest(ctx, env, dir, argvs, junit, nil, &rec)
	if err != nil {
		return err
	}
	var units []jest.Unit
	for _, u := range shard.Units {
		if u.Pattern != "" {
			units = append(units, u)
		}
	}
	if first := len(reports) - len(units); first >= 0 {
		if err := trimJestGroups(env, dir, plan, units, first, reports[first:]); err != nil {
			return err
		}
	}
	return writeJestRecord(env, dir, planJSON, rec, reports)
}

func trimJestGroups(env Env, dir string, plan jest.Plan, units []jest.Unit, first int, reports []jest.Results) error {
	for i, u := range units {
		owns := plan.Owns(u)
		if owns == nil || i >= len(reports) {
			continue
		}
		report := filepath.Join(dir, fmt.Sprintf("report-%d.json", first+i))
		if err := trimJestFile(report, func(raw []byte) ([]byte, error) { return jest.TrimReport(raw, owns) }); err != nil {
			return err
		}
		if err := trimJestFile(filepath.Join(dir, fmt.Sprintf("junit-%d.xml", first+i)), func(raw []byte) ([]byte, error) { return jest.TrimJUnit(raw, owns) }); err != nil {
			return err
		}
		if res, ok := readJestReport(env.Dir, report); ok {
			reports[i] = res
		}
	}
	return nil
}

func trimJestFile(path string, trim func([]byte) ([]byte, error)) error {
	raw, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	trimmed, err := trim(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return pwWrite(path, trimmed)
}

type jestOutcome struct {
	exit       int
	user, sys  time.Duration
	peakRSSKiB int64
	report     jest.Results
}

func (rec *jestRecord) add(outs []jestOutcome) []jest.Results {
	if rec.ExitCodes == nil {
		rec.ExitCodes = []int{}
	}
	reports := make([]jest.Results, len(outs))
	for i, out := range outs {
		rec.ExitCodes = append(rec.ExitCodes, out.exit)
		rec.UserMS += out.user.Milliseconds()
		rec.SysMS += out.sys.Milliseconds()
		rec.PeakRSSKiB = max(rec.PeakRSSKiB, out.peakRSSKiB)
		reports[i] = out.report
	}
	return reports
}

func runJestProcess(ctx context.Context, env Env, dir string, index int, argv []string, junit bool, extra map[string]string) (jestOutcome, error) {
	return runJestLogged(ctx, env, dir, filepath.Join(dir, jestLog), index, argv, junit, extra)
}

func runJestLogged(ctx context.Context, env Env, dir, log string, index int, argv []string, junit bool, extra map[string]string) (jestOutcome, error) {
	launch := jest.Launch(env.Dir)
	argv = jestLaunched(launch, argv)
	host := jestHostTmp(env)
	stepEnv := map[string]string{"TMPDIR": host}
	maps.Copy(stepEnv, extra)
	if key, value, ok := jestSearchPath(env, launch.Path); ok {
		stepEnv[key] = value
	}
	if runtime.GOOS == "windows" {
		stepEnv["TMP"], stepEnv["TEMP"] = host, host
	}
	if junit {
		stepEnv["JEST_JUNIT_OUTPUT_DIR"] = dir
		stepEnv["JEST_JUNIT_OUTPUT_NAME"] = fmt.Sprintf("junit-%d.xml", index)
		stepEnv["JEST_JUNIT_SUITE_NAME"] = "{filepath}"
	}
	tmp, err := os.MkdirTemp(env.temp(), "jest-")
	if err != nil {
		return jestOutcome{}, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	out := (local.Executor{Environ: env.Environ}).Execute(ctx, port.Invocation{
		Step:   port.Step{Run: []string{quoteShell(argv)}, Env: stepEnv},
		Dir:    env.Dir,
		Log:    log,
		TmpDir: tmp,
	})
	if out.ExitCode < 0 {
		reason := out.Reason
		if reason == "" {
			reason = "jest did not exit"
		}
		return jestOutcome{}, fmt.Errorf("invocation %d: %s", index, reason)
	}
	res, _ := readJestReport(env.Dir, filepath.Join(dir, fmt.Sprintf("report-%d.json", index)))
	return jestOutcome{exit: out.ExitCode, user: out.UserCPU, sys: out.SystemCPU, peakRSSKiB: out.PeakRSSKiB, report: res}, nil
}

func runJestProcesses(ctx context.Context, env Env, dir string, first int, argvs [][]string, junit bool, extra map[string]string) ([]jestOutcome, error) {
	outs := make([]jestOutcome, len(argvs))
	errs := make([]error, len(argvs))
	var wg sync.WaitGroup
	for i, argv := range argvs {
		log := filepath.Join(dir, fmt.Sprintf("log-%d.txt", first+i))
		wg.Go(func() { outs[i], errs[i] = runJestLogged(ctx, env, dir, log, first+i, argv, junit, extra) })
	}
	wg.Wait()
	return outs, errors.Join(errs...)
}

func executeJest(ctx context.Context, env Env, dir string, argvs [][]string, junit bool, extra map[string]string, rec *jestRecord) ([]jest.Results, error) {
	start := env.Now()
	first := len(rec.ExitCodes)
	outs := make([]jestOutcome, 0, len(argvs))
	for i, argv := range argvs {
		out, err := runJestProcess(ctx, env, dir, first+i, argv, junit, extra)
		if err != nil {
			return nil, fmt.Errorf("shard %d %w", rec.Shard, err)
		}
		outs = append(outs, out)
	}
	rec.WallMS += env.Now().Sub(start).Milliseconds()
	return rec.add(outs), nil
}

func writeJestRecord(env Env, dir string, planJSON []byte, rec jestRecord, reports []jest.Results) error {
	if err := pwWrite(filepath.Join(dir, jestPlanFile), append(slices.Clone(planJSON), '\n')); err != nil {
		return err
	}
	if err := writeJestShardTimes(filepath.Join(dir, jestTimesName), env.Now().UTC(), reports); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return pwWrite(filepath.Join(dir, jestRecordName), append(encoded, '\n'))
}

func runJestWhole(ctx context.Context, env Env, args []string, times timing.File, dir string, junit bool, level string, stdout io.Writer) (string, error) {
	if err := cleanJestRecord(dir); err != nil {
		return "", err
	}
	output := filepath.Join(dir, "report-0.json")
	argv := append([]string{"npx", "jest", "--json", "--outputFile=" + output}, args...)
	rec := jestRecord{Schema: recordSchema, Shard: 1, Of: 1, Invocations: 1}
	reports, err := executeJest(ctx, env, dir, [][]string{argv}, junit, nil, &rec)
	if err != nil {
		return "", err
	}
	if !jestReportComplete(output, reports[0]) {
		rec.ExitCodes[0] = max(rec.ExitCodes[0], 1)
	}
	var files []jest.File
	repeats := map[string]int{}
	listed := map[string]bool{}
	for _, f := range reports[0].Files {
		if listed[f.Path] {
			repeats[f.Path] = max(repeats[f.Path], 1) + 1
			continue
		}
		listed[f.Path] = true
		info, statErr := os.Stat(filepath.Join(env.Dir, filepath.FromSlash(f.Path)))
		if statErr != nil {
			info, statErr = os.Stat(f.Path)
		}
		size := int64(0)
		if statErr == nil {
			size = info.Size()
		}
		files = append(files, jest.File{Path: f.Path, Size: size})
	}
	plan, err := jest.Build(jest.Options{Dir: env.Dir, Args: args, Files: files, Repeats: repeats, Times: times, Count: 1, Level: jest.LevelFile})
	if err != nil {
		return "", err
	}
	id, raw, err := jestPlanIdentity(plan)
	if err != nil {
		return "", err
	}
	rec.Plan = id
	fmt.Fprintf(stdout, "plan     %s in 1 process\n", plural(len(plan.Files), "file"))
	return dir, writeJestRecord(env, dir, raw, rec, reports)
}

type jestAssignRequest struct {
	Options  jest.Options `json:"options"`
	Index    int          `json:"index"`
	Plan     string       `json:"plan"`
	Cache    string       `json:"cache,omitempty"`
	Graph    string       `json:"graph,omitempty"`
	Replay   string       `json:"replay,omitempty"`
	RunAll   bool         `json:"run_all,omitempty"`
	Affected bool         `json:"affected,omitempty"`
	Changed  []string     `json:"changed,omitempty"`
	Unknown  string       `json:"unknown,omitempty"`
}

type jestChange struct {
	affected bool
	changed  []string
	unknown  string
}

const jestEmptyReport = `{"numTotalTestSuites":0,"testResults":[]}` + "\n"

func runJestShardInJest(ctx context.Context, env Env, opts jest.Options, index int, dir string, junit bool, change jestChange, stdout io.Writer) error {
	if err := cleanJestRecord(dir); err != nil {
		return err
	}
	work, err := os.MkdirTemp(env.temp(), "jest-shard-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	sequencer, err := jest.WriteSequencer(work)
	if err != nil {
		return err
	}
	planPath := filepath.Join(dir, jestPlanFile)
	request := filepath.Join(work, "request.json")
	cacheDir := jestResultCache(env)
	raw, err := json.Marshal(jestAssignRequest{
		Options: opts, Index: index, Plan: planPath, Cache: cacheDir, Graph: filepath.Join(env.cache(), "vtc", "jsgraph"),
		Replay: filepath.Join(dir, jestReplayName), RunAll: junit, Affected: change.affected, Changed: change.changed, Unknown: change.unknown,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(request, raw, 0o600); err != nil {
		return err
	}
	argv, err := jest.ShardCommand([]string{"npx", "jest"}, opts.Args, index, opts.Count, sequencer, filepath.Join(dir, "report-0.json"))
	if err != nil {
		return err
	}
	rec := jestRecord{Schema: recordSchema, Shard: index, Of: opts.Count}
	extra := map[string]string{"VTC_JEST_EXE": env.Exe, "VTC_JEST_REQUEST": request}
	start := env.Now()
	mainDone := make(chan struct{})
	var mainOut jestOutcome
	var mainErr error
	go func() {
		defer close(mainDone)
		mainOut, mainErr = runJestProcess(ctx, env, dir, 0, argv, junit, extra)
	}()
	planJSON, plan, planErr := waitJestPlan(planPath, mainDone)
	var groupUnits []jest.Unit
	var groupOuts []jestOutcome
	var groupErr error
	if planErr == nil && index <= len(plan.Shards) {
		var groups [][]string
		for _, u := range plan.Shards[index-1].Units {
			if u.Pattern == "" {
				continue
			}
			argv, err := jest.Invocation{Files: []string{u.File}, Pattern: u.Pattern}.Command(filepath.Join(dir, fmt.Sprintf("report-%d.json", 1+len(groups))), plan.Args)
			if err != nil {
				groupErr = err
				break
			}
			groupUnits = append(groupUnits, u)
			groups = append(groups, argv)
		}
		if groupErr == nil && len(groups) > 0 {
			fmt.Fprintf(stdout, "cut      shard %d runs %s of files cut by test beside its Jest process\n", index, plural(len(groups), "group"))
			groupOuts, groupErr = runJestProcesses(ctx, env, dir, 1, groups, junit, nil)
		}
	}
	<-mainDone
	rec.WallMS = env.Now().Sub(start).Milliseconds()
	if err := errors.Join(mainErr, groupErr); err != nil {
		return fmt.Errorf("shard %d %w", index, err)
	}
	reports := rec.add([]jestOutcome{mainOut})
	if planErr != nil {
		return fmt.Errorf("shard %d: jest exited %d before it asked for the plan; see %s", index, rec.ExitCodes[0], filepath.Join(dir, jestLog))
	}
	sum := sha256.Sum256(planJSON)
	rec.Plan = hex.EncodeToString(sum[:])
	fmt.Fprintf(stdout, "plan     %s in %s, shard %d in 1 process\n", plural(len(plan.Files), "file"), plural(len(plan.Shards), "shard"), index)
	if index <= len(plan.Shards) {
		fmt.Fprintf(stdout, "shard %d  estimate %s\n", index, plan.Shards[index-1].Cost.Round(time.Millisecond))
	}
	replay, haveReplay, err := readJestReplay(dir)
	if err != nil {
		return err
	}
	if replay.Affected {
		fmt.Fprintf(stdout, "affected %d of %s: %s\n", replay.Selected, plural(replay.Listed, "test file"), replay.Selection)
	}
	if reports, err = jestReplayMerge(env, dir, cacheDir, replay, &rec, reports, stdout); err != nil {
		return err
	}
	if replay.Reason != "" {
		fmt.Fprintf(stdout, "note     nothing is replayed: %s\n", strings.TrimPrefix(replay.Reason, resultcache.ErrUncacheable.Error()+": "))
	}
	if n := len(replay.Entries); n > 0 {
		fmt.Fprintf(stdout, "cache    shard %d replays %s\n", index, plural(n, "passing file"))
	}
	noneReached := haveReplay && replay.Affected && replay.Selected == 0 && replay.Listed > 0
	if (plan.EmptyShard(index) || noneReached) && rec.ExitCodes[0] != 0 {
		if res, ok := readJestReport(env.Dir, filepath.Join(dir, "report-0.json")); !ok || len(res.Files) == 0 {
			if len(groupOuts) == 0 {
				rec.ExitCodes, reports = []int{}, nil
			} else {
				if err := pwWrite(filepath.Join(dir, "report-0.json"), []byte(jestEmptyReport)); err != nil {
					return err
				}
				rec.ExitCodes[0], reports[0] = 0, jest.Results{}
			}
		}
	}
	more := rec.add(groupOuts)
	if err := trimJestGroups(env, dir, plan, groupUnits, 1, more); err != nil {
		return err
	}
	reports = append(reports, more...)
	rec.Invocations = len(rec.ExitCodes)
	rec.Empty = rec.Invocations == 0
	return writeJestRecord(env, dir, planJSON, rec, reports)
}

func waitJestPlan(path string, done <-chan struct{}) ([]byte, jest.Plan, error) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		finished := false
		select {
		case <-done:
			finished = true
		case <-tick.C:
		}
		raw, err := os.ReadFile(filepath.Clean(path))
		if err == nil {
			raw = bytes.TrimSpace(raw)
			var plan jest.Plan
			if json.Unmarshal(raw, &plan) == nil {
				return raw, plan, nil
			}
		}
		if finished {
			if err == nil {
				err = errors.New("plan.json is not a plan")
			}
			return nil, jest.Plan{}, err
		}
	}
}

func jestWorkers(args []string) int {
	workers := 0
	for i := 0; i < len(args); i++ {
		name, value, ok := strings.Cut(args[i], "=")
		if name != "--maxWorkers" && name != "--max-workers" && name != "-w" {
			continue
		}
		if !ok && i+1 < len(args) {
			i++
			value = args[i]
		}
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			workers = n
		} else {
			workers = 0
		}
	}
	return workers
}

func jestAssignCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return badUsage("jest assign is called by the Jest sequencer vtc writes: jest assign <request> <i/n>")
	}
	raw, err := os.ReadFile(filepath.Clean(args[0]))
	if err != nil {
		return err
	}
	var req jestAssignRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return fmt.Errorf("assign request: %w", err)
	}
	index, count, err := parseJestShard(args[1])
	if err != nil {
		return err
	}
	if index != req.Index || count != req.Options.Count {
		return fmt.Errorf("jest asked for shard %d/%d, vtc planned %d/%d", index, count, req.Index, req.Options.Count)
	}
	var listing jest.Listing
	if err := json.NewDecoder(os.Stdin).Decode(&listing); err != nil {
		return fmt.Errorf("assign listing: %w", err)
	}
	graph := &jestGraph{root: req.Options.Dir, listing: listing, cache: req.Graph}
	replay := jestReplay{Listed: len(listing.Paths), Affected: req.Affected}
	paths := listing.Paths
	if req.Affected {
		paths, replay.Selection = jestSelectAffected(ctx, env, req, graph, paths)
	}
	replay.Selected = len(paths)
	plan, keep, err := jest.Assign(req.Options, index, paths)
	if err != nil {
		return err
	}
	if req.Replay != "" {
		keep = jestReplayLookup(req, graph, plan, keep, &replay)
		encoded, err := json.Marshal(replay)
		if err != nil {
			return err
		}
		if err := pwWrite(req.Replay, append(encoded, '\n')); err != nil {
			return err
		}
	}
	_, planJSON, err := jestPlanIdentity(plan)
	if err != nil {
		return err
	}
	if err := pwWrite(req.Plan, append(planJSON, '\n')); err != nil {
		return err
	}
	out, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", out)
	return err
}

func jestLaunched(launch jest.Launcher, argv []string) []string {
	if len(argv) < 2 || argv[0] != "npx" || argv[1] != "jest" {
		return argv
	}
	return slices.Concat(launch.Argv, argv[2:])
}

func jestSearchPath(env Env, bins []string) (string, string, bool) {
	if len(bins) == 0 {
		return "", "", false
	}
	key, value := "PATH", ""
	for _, kv := range env.Environ {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (k == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(k, "PATH"))) {
			key, value = k, v
		}
	}
	parts := slices.Clone(bins)
	if value != "" {
		parts = append(parts, value)
	}
	return key, strings.Join(parts, string(os.PathListSeparator)), true
}

func jestReportComplete(path string, res jest.Results) bool {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return false
	}
	var head struct {
		Total int `json:"numTotalTestSuites"`
	}
	start := bytes.IndexByte(raw, '{')
	if start < 0 || json.Unmarshal(raw[start:], &head) != nil {
		return false
	}
	return head.Total == len(res.Files)
}

func readJestReport(dir, path string) (jest.Results, bool) {
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return jest.Results{}, false
	}
	res, err := jest.ParseResults(dir, raw)
	if err != nil {
		return jest.Results{}, false
	}
	return res, true
}

func writeJestShardTimes(path string, at time.Time, reports []jest.Results) error {
	var f timing.File
	if err := f.Record(jest.Timings(at, true, reports...)); err != nil {
		return err
	}
	return timing.Write(path, f)
}

func cleanJestRecord(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == jestRecordName || name == jestPlanFile || name == jestTimesName || name == jestLog || name == jestReplayName:
		case strings.HasPrefix(name, "log-") && strings.HasSuffix(name, ".txt"):
		case strings.HasPrefix(name, "report-") && strings.HasSuffix(name, ".json"):
		case strings.HasPrefix(name, "junit-") && strings.HasSuffix(name, ".xml"):
		default:
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func jestHostTmp(env Env) string {
	for _, kv := range slices.Backward(env.Environ) {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok && v != "" {
			return v
		}
	}
	return os.TempDir()
}

func quoteShell(words []string) string {
	var b strings.Builder
	for i, word := range words {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteByte('\'')
		b.WriteString(strings.ReplaceAll(word, "'", `'"'"'`))
		b.WriteByte('\'')
	}
	return b.String()
}

func finishJestShard(env Env, dir string, stdout io.Writer) error {
	rec, err := readJestRecord(dir)
	if err != nil {
		return err
	}
	failed, files := false, 0
	var bad []string
	for i, code := range rec.ExitCodes {
		res, ok := readJestReport(env.Dir, filepath.Join(dir, fmt.Sprintf("report-%d.json", i)))
		if code != 0 || !ok {
			failed = true
		}
		files += len(res.Files)
		for _, file := range res.Files {
			if file.Status == jest.StatusFailed {
				bad = append(bad, file.Path)
				failed = true
			}
		}
	}
	slices.Sort(bad)
	bad = slices.Compact(bad)
	fmt.Fprintf(stdout, "shard %d of %d  record %s\n", rec.Shard, rec.Of, dir)
	for _, path := range bad {
		fmt.Fprintf(stdout, "fail     %s\n", path)
	}
	printJestResources(stdout, rec.WallMS, rec.UserMS+rec.SysMS, rec.PeakRSSKiB)
	if failed {
		return errFailed
	}
	replay, _, err := readJestReplay(dir)
	if err != nil {
		return err
	}
	if why := jestNothingRan(replay, files); why != "" {
		fmt.Fprintf(stdout, "NO TEST RAN: %s\n", why)
	}
	return nil
}

func jestNothingRan(replay jestReplay, files int) string {
	switch held := len(replay.Entries); {
	case files > held:
		return ""
	case held > 0:
		return fmt.Sprintf("the passes of %s come from earlier runs (VTC_RESULT_CACHE=off runs them)", plural(held, "test file"))
	case replay.Affected && replay.Selected == 0:
		return "no test file reaches the change (vtc jest run --all runs every file)"
	}
	return "this shard holds no test file"
}

func jestCheckCmd(env Env, args []string, stdout io.Writer) error {
	c := jestCheckForm
	fs := flagSet(c)
	junitOut := fs.String("junit", "", "")
	summaryOut := fs.String("summary", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) == 0 {
		return badUsage("jest check takes the records of the shards: vtc jest check <record dir...>")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	return emitJestCheck(env, positional, *junitOut, *summaryOut, stdout, 0, false, "", "")
}

type jestLoaded struct {
	arg     string
	dir     string
	rec     jestRecord
	reports []jest.Results
	files   jest.Results
	junits  [][]byte
}

func emitJestCheck(env Env, dirs []string, junitOut, summaryOut string, stdout io.Writer, wall time.Duration, haveWall bool, timesPath, level string) error {
	loaded, plan, err := loadJestRecords(env, dirs)
	if err != nil {
		return err
	}
	var all []jest.Results
	perShard := make([]jest.Results, len(plan.Shards))
	var junits [][]byte
	var userMS, sysMS, peak int64
	var slowest int64
	for _, item := range loaded {
		all = append(all, item.reports...)
		perShard[item.rec.Shard-1] = item.files
		junits = append(junits, item.junits...)
		userMS += item.rec.UserMS
		sysMS += item.rec.SysMS
		peak = max(peak, item.rec.PeakRSSKiB)
		slowest = max(slowest, item.rec.WallMS)
	}
	complete := plan.Check(all, nil)
	badExit := false
	for _, item := range loaded {
		for _, code := range item.rec.ExitCodes {
			if code != 0 {
				badExit = true
			}
		}
	}
	if junitOut != "" && len(junits) > 0 {
		merged, err := jest.MergeJUnit(junits...)
		if err != nil {
			return err
		}
		if err := pwWrite(env.pwPath(junitOut), merged); err != nil {
			return err
		}
	}
	folded, err := plan.Fold(perShard)
	if err != nil {
		return err
	}
	if summaryOut != "" {
		if err := pwWrite(env.pwPath(summaryOut), []byte(jest.Summary(folded...))); err != nil {
			return err
		}
	}
	var files, tests, passed, failed, skipped int
	seen := map[string]bool{}
	var bad []string
	for _, shard := range folded {
		for _, file := range shard.Files {
			if !seen[file.Path] {
				seen[file.Path] = true
				files++
			}
			if file.Status == jest.StatusFailed {
				bad = append(bad, file.Path)
			}
			for _, test := range file.Tests {
				tests++
				switch test.Status {
				case jest.StatusPassed:
					passed++
				case jest.StatusFailed:
					failed++
				default:
					skipped++
				}
			}
		}
	}
	slices.Sort(bad)
	bad = slices.Compact(bad)
	fmt.Fprintf(stdout, "check    %d files, %d tests, %d passed, %d failed, %d skipped\n", files, tests, passed, failed, skipped)
	if complete == nil {
		fmt.Fprintf(stdout, "ok       every one of the %d test files ran exactly once\n", len(plan.Files))
	} else {
		fmt.Fprintf(stdout, "FAIL     %s\n", strings.ReplaceAll(complete.Error(), "\n", "; "))
	}
	if badExit && len(bad) == 0 {
		fmt.Fprintf(stdout, "FAIL     a jest process exited nonzero\n")
	}
	for _, path := range bad {
		fmt.Fprintf(stdout, "fail     %s\n", path)
	}
	wallMS := slowest
	if haveWall {
		wallMS = wall.Milliseconds()
	}
	printJestResources(stdout, wallMS, userMS+sysMS, peak)
	if complete == nil && haveWall {
		path := timesPath
		if path == "" {
			path = jestTimesFile
		}
		if err := recordJestTimes(env, path, all); err != nil {
			return err
		}
	}
	if complete != nil || badExit || len(bad) > 0 {
		return errFailed
	}
	if files == 0 {
		fmt.Fprintln(stdout, "NO TEST RAN: the records hold no test file")
	}
	return nil
}

func loadJestRecords(env Env, dirs []string) ([]jestLoaded, jest.Plan, error) {
	var loaded []jestLoaded
	seen := map[int]string{}
	var plan jest.Plan
	var planID string
	for _, arg := range dirs {
		dir := env.pwPath(arg)
		if filepath.Base(dir) == jestRecordName {
			dir = filepath.Dir(dir)
		}
		rec, err := readJestRecord(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, jest.Plan{}, fmt.Errorf("%s has no record", arg)
			}
			return nil, jest.Plan{}, err
		}
		if planID == "" {
			planID = rec.Plan
			plan, err = readJestPlan(dir, rec.Plan)
			if err != nil {
				return nil, jest.Plan{}, fmt.Errorf("%s: %w", arg, err)
			}
		} else if rec.Plan != planID {
			return nil, jest.Plan{}, fmt.Errorf("%s and %s ran different plans", seenPlanDir(loaded, planID), arg)
		}
		if rec.Of != len(plan.Shards) || rec.Shard < 1 || rec.Shard > len(plan.Shards) {
			return nil, jest.Plan{}, fmt.Errorf("%s says shard %d of %d", arg, rec.Shard, rec.Of)
		}
		if prev, ok := seen[rec.Shard]; ok {
			return nil, jest.Plan{}, fmt.Errorf("shard %d has two records: %s and %s", rec.Shard, prev, arg)
		}
		seen[rec.Shard] = arg
		if rec.Invocations != len(rec.ExitCodes) {
			return nil, jest.Plan{}, fmt.Errorf("%s record has %d invocations and %d exit codes", arg, rec.Invocations, len(rec.ExitCodes))
		}
		item := jestLoaded{arg: arg, dir: dir, rec: rec}
		for i := range rec.Invocations {
			res, ok := readJestReport(env.Dir, filepath.Join(dir, fmt.Sprintf("report-%d.json", i)))
			if !ok {
				res = jest.Results{}
			}
			item.reports = append(item.reports, res)
			item.files.Files = append(item.files.Files, res.Files...)
			junitPath := filepath.Join(dir, fmt.Sprintf("junit-%d.xml", i))
			if raw, err := os.ReadFile(filepath.Clean(junitPath)); err == nil {
				item.junits = append(item.junits, raw)
			}
		}
		loaded = append(loaded, item)
	}
	for i := 1; i <= len(plan.Shards); i++ {
		if _, ok := seen[i]; !ok {
			return nil, jest.Plan{}, fmt.Errorf("shard %d has no record", i)
		}
	}
	return loaded, plan, nil
}

func seenPlanDir(loaded []jestLoaded, id string) string {
	for _, item := range loaded {
		if item.rec.Plan == id {
			return item.arg
		}
	}
	return ""
}

func readJestRecord(dir string) (jestRecord, error) {
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, jestRecordName)))
	if err != nil {
		return jestRecord{}, fmt.Errorf("read record: %w", err)
	}
	var rec jestRecord
	if err := json.Unmarshal(data, &rec); err != nil || rec.Schema != recordSchema {
		return jestRecord{}, fmt.Errorf("%s is not a jest shard record of this version", filepath.Join(dir, jestRecordName))
	}
	if rec.ExitCodes == nil {
		rec.ExitCodes = []int{}
	}
	return rec, nil
}

func readJestPlan(dir, id string) (jest.Plan, error) {
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, jestPlanFile)))
	if err != nil {
		return jest.Plan{}, fmt.Errorf("read plan: %w", err)
	}
	sum := sha256.Sum256(bytes.TrimSpace(data))
	if hex.EncodeToString(sum[:]) != id {
		return jest.Plan{}, fmt.Errorf("plan.json does not match record %s", id)
	}
	var plan jest.Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		return jest.Plan{}, fmt.Errorf("plan.json: %w", err)
	}
	return plan, nil
}

func recordJestTimes(env Env, path string, reports []jest.Results) error {
	full := env.pwPath(path)
	f, err := timing.Read(full)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read timings: %w", err)
		}
		f = timing.File{}
	}
	if err := f.Record(jest.Timings(env.Now().UTC(), true, reports...)); err != nil {
		return err
	}
	return timing.Write(full, f)
}

func jestTimesCmd(env Env, args []string, stdout io.Writer) error {
	c := jestTimesForm
	fs := flagSet(c)
	out := fs.String("out", jestTimesFile, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) < 2 || positional[0] != "merge" {
		return badUsage("jest times takes merge and the files to merge: vtc jest times merge <file|record dir...>")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	var paths []string
	for _, arg := range positional[1:] {
		p := env.pwPath(arg)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			p = filepath.Join(p, jestTimesName)
		}
		paths = append(paths, p)
	}
	merged, err := timing.Merge(paths...)
	if err != nil {
		return err
	}
	dest := env.pwPath(*out)
	if err := timing.Write(dest, merged); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "times    %s merged into %s\n", plural(jestTimedFiles(merged), "file"), dest)
	return nil
}

func printJestResources(stdout io.Writer, wallMS, cpuMS, peakKiB int64) {
	fmt.Fprintf(stdout, "resources wall %s cpu %s rss %s\n", textDuration(wallMS), textDuration(cpuMS), jestRSS(peakKiB))
}

func jestRSS(kib int64) string {
	if kib <= 0 {
		return "0 MiB"
	}
	return fmt.Sprintf("%d MiB", (kib+512)/1024)
}

func jestChanges(ctx context.Context, env Env, base string) ([]string, string, error) {
	alone, remote := "", ""
	if base == "" {
		var err error
		if base, err = defaultBase(ctx, env); err != nil {
			return nil, "", err
		}
		if name, ok := strings.CutPrefix(base, "origin/"); name == gitrepo.Branch(ctx, env.Dir) {
			if !ok {
				return nil, name + " is the default branch itself, so there is no base to compare with (fix: pass --base <rev>)", nil
			}
			alone, remote = name, base
		} else if why := nothingNewOnDefault(ctx, env, base); why != "" {
			return nil, why, nil
		}
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, base)
	if err != nil {
		return nil, "", err
	}
	if ch.Unknown != "" {
		return nil, ch.Unknown, nil
	}
	files := make([]string, 0, len(ch.Files))
	for _, f := range ch.Files {
		if f != stateDir && !strings.HasPrefix(f, stateDir+"/") {
			files = append(files, f)
		}
	}
	if len(files) == 0 && alone != "" {
		return nil, alone + " is the default branch itself and holds nothing " + remote + " does not", nil
	}
	return files, "", nil
}
