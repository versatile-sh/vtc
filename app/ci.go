package app

import (
	"bytes"
	"cmp"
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
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/report/cover"
	"github.com/versatile-sh/vtc/internal/report/junit"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/spec"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/internal/vxengine"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const (
	defaultPlanFile  = ".vtc/plan.json"
	defaultTimesFile = ".vtc/times.json"
	defaultShardDir  = ".vtc/shards"
)

var ciPlanCommand = command{
	name: "plan", args: "[task...]", example: "vtc plan unit --shards 4",
	summary: "Print the plan of a run (waves, shards, estimates, the selection); with --shards, freeze a plan of n shards for n machines.",
	about: "vtc plan <task> --shards n lists the packages of a split go test task once (and the tests of each package\n" +
		"it cuts, with tests: true), assigns them to n shards by recorded time and writes the plan with the tree hash, the\n" +
		"flags and the listing digest. Unknown units are estimated at the median. Keep the plan under .vtc/: a file\n" +
		"elsewhere in the tree changes its hash and every shard refuses it.",
	options: []option{
		{[]string{"shards"}, "<n>", "the number of shards, one per machine or CI job"},
		{[]string{"out"}, "<file>", "where to write the plan (default " + defaultPlanFile + ")"},
		{[]string{"times"}, "<file>", "the timing file of earlier shards, as vtc times merge writes it (default " + defaultTimesFile + ";\nwhen it does not exist, the times of local runs under .vtc/times)"},
		{[]string{"build"}, "", "also build and vet every test binary once into build/ beside the plan, for vtc test to run\non each shard instead of compiling (-count=1 steps; ship build/ with the plan)"},
		{[]string{"json"}, "", "print what was written as JSON"},
		{[]string{"affected"}, "", "plan only the packages the change since --base reaches, as run --affected selects them; a task the\nchange does not reach plans no unit, and its empty shards start no go test"},
		{[]string{"select-from"}, "<file|->", "plan only the units of a vtc.selection/1 document an external selector wrote (- reads standard input);\nit must be for this task, splitter and commit, and name only listed units and tests; unselected units never count as passed"},
		baseOption, forceSelectionOption, gateOption, cwdOption,
	},
}

var testCommand = command{
	name: "test", example: "vtc test --shard 0", summary: "Run one shard of a plan on this machine and write its record.",
	about: "Refuses to run when the tree hash, the go test flags, GOFLAGS or the go toolchain differ from the plan's. Writes\n" +
		"record.json, the go test -json stream (test.json), the shard's timings (times.json) and, with --cover, cover.out.\n" +
		"The exit status is the shard's true verdict.",
	options: []option{
		{[]string{"plan"}, "<file>", "the plan file (default " + defaultPlanFile + ")"},
		{[]string{"shard"}, "<i>", "the shard to run, from 0"},
		{[]string{"workers"}, "<n>", "lanes of this shard running at once (default 1, as before); a lane runs its go test commands in order"},
		{[]string{"out"}, "<dir>", "where to write the record (default " + defaultShardDir + "/<i>)"},
		{[]string{"cover"}, "", "write a coverage profile, cover.out, for vtc check --cover to merge"},
		{[]string{"results"}, "<file>", "replay the passing results this file holds, and write those of a passed shard beside its record\nfor vtc check --results to join"},
		{[]string{"flaky"}, "<n>", "rerun each failed test alone up to n times and label it flaky, passes-alone or failing; the\nverdict stays fail"},
		{[]string{"flaky-pass"}, "", "with --flaky: count the shard as passed when every failure was labelled flaky or passes-alone.\nRisk: a real bug that fails only sometimes, or only next to other tests, then passes the check"},
		{[]string{"junit"}, "<file>", "write this shard's JUnit XML"},
		{[]string{"summary"}, "<file>", "write this shard's Markdown summary, for example to $GITHUB_STEP_SUMMARY"},
		gateOption, cwdOption,
	},
}

var timesCommand = command{
	name: "times", args: "[filter] | merge <file|record dir...>", example: "vtc times --top 10 --sort wall",
	summary: "Show the slowest packages, tests or steps with their trend; times merge joins shard timings for the next plan.",
	about: "Without merge: reads the last --runs runs under .vtc/runs/ and lists what took longest in the latest one, against the\n" +
		"median of the earlier ones (TREND), with one block per run (LAST RUNS). A filter keeps names that contain it.\n" +
		"With merge: each argument is a times.json or a shard record directory. Pass the previous merged file too, so the last\n" +
		"runs of every unit are kept. A unit no plan listed in the last --keep-plans plans is dropped. The result is the file\n" +
		"to cache between CI runs and give to vtc plan --times.",
	options: append(slices.Clone(timesViewOptions),
		option{[]string{"out"}, "<file>", "merge: where to write the merged file (default " + defaultTimesFile + ")"},
		option{[]string{"keep-plans"}, "<n>", "merge: drop the timing of a unit that none of the last n plans listed (default 5)"},
		option{[]string{"task"}, "<task>", "merge: merge only the timings of this task (default: the task of the shard records)"},
		cwdOption),
}

var checkCommand = command{
	name: "check", args: "<plan> <record...>", example: "vtc check .vtc/plan.json .vtc/shards/0 .vtc/shards/1", summary: "Check that the shards of a plan ran every unit exactly once, then report.",
	about: "Fails when a planned package or test ran in no shard or in two, ran without being planned, a shard has no record\n" +
		"or two, or a record ran on another tree or with other flags. The exit status is the true verdict: 1 when the check\n" +
		"fails or any shard failed. Each record is a shard record directory or its record.json.",
	options: []option{
		{[]string{"junit"}, "<file>", "write the merged JUnit XML"},
		{[]string{"summary"}, "<file>", "write a Markdown summary, for example to $GITHUB_STEP_SUMMARY"},
		{[]string{"cover"}, "<file>", "write the merged coverage profile; every shard must have run with --cover"},
		{[]string{"results"}, "<file>", "join the results of the passed shards into this file, for vtc test --results of the next run"},
		{[]string{"json"}, "", "print the verdict as JSON"},
		cwdOption,
	},
}

func hasFlag(args []string, name string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		a = strings.TrimLeft(a, "-")
		return a == name || strings.HasPrefix(a, name+"=")
	})
}

func ciPlanCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	c := ciPlanCommand
	fs := flagSet(c)
	shards := fs.Int("shards", 0, "")
	out := fs.String("out", defaultPlanFile, "")
	timesPath := fs.String("times", "", "")
	buildFlag := fs.Bool("build", false, "")
	gate := fs.String("gate", "", "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	affected := fs.Bool("affected", false, "")
	base := fs.String("base", "", "")
	forceSelection := fs.Bool("force-selection", false, "")
	selectFrom := fs.String("select-from", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if *selectFrom != "" && *affected {
		return badUsage("--select-from and --affected are two selections: use one")
	}
	if (*base != "" || *forceSelection) && !*affected {
		return badUsage("--base and --force-selection need --affected")
	}
	if len(positional) != 1 {
		return badUsage("plan --shards takes one task: vtc plan <task> --shards n")
	}
	if *shards < 1 {
		return badUsage("--shards must be at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	tctx, tasking := trace.Start(ctx, "config", "ci-task")
	t, err := ciTaskBase(tctx, env, *gate, positional[0])
	if err != nil {
		tasking.End()
		return err
	}
	if t.modular() {
		if err := t.refuseModular(*affected, *selectFrom != "", *buildFlag || buildsAtPlan(t.step)); err != nil {
			tasking.End()
			return err
		}
	}
	type listing struct {
		files   []ci.TestFiles
		modules []ci.Module
		err     error
	}
	listCh := make(chan listing, 1)
	listTask := t
	go func() {
		lctx, span := trace.Start(ctx, "golist", "test-files")
		files, modules, err := listModules(lctx, listTask)
		span.End()
		listCh <- listing{files, modules, err}
	}()
	t, err = resolveIdentity(tctx, env, t)
	tasking.End()
	if err != nil {
		return err
	}
	t.identity = recordUntracked(ctx, env, t.identity)
	_, timing := trace.Start(ctx, "times", "load")
	times, source, err := loadTimes(env, t.step.ID, *timesPath, stderr)
	timing.End()
	if err != nil {
		return err
	}
	trace.File(ctx, "read", env.path(cmp.Or(*timesPath, defaultTimesFile)))
	res := <-listCh
	listed, err := res.files, res.err
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	build := *buildFlag || buildsAtPlan(t.step)
	warnUnmatched(stderr, t, res.files, res.modules)
	selection, narrowed := "", ""
	if *affected {
		keep, why, err := ciAffected(ctx, env, t, *base, *forceSelection)
		if err != nil {
			return err
		}
		if keep != nil {
			if len(listed) > 0 {
				narrowed = why
			}
			listed = slices.DeleteFunc(listed, func(p ci.TestFiles) bool { return !keep[p.ImportPath] })
		}
		selection = why
	}
	var chosen *ci.Selection
	var forceCut []string
	var chosenFile ci.SelectionFile
	var chosenDigest string
	fullListing := make([]string, len(listed))
	for i, p := range listed {
		fullListing[i] = p.ImportPath
	}
	if *selectFrom != "" {
		if chosenFile, chosenDigest, err = readSelection(env, *selectFrom, t); err != nil {
			return err
		}
		if listed, err = chosenFile.Pick(listed); err != nil {
			return codedUsage(codeSelectionRefused, err.Error())
		}
		selection = "by an external selection"
	}
	_, scanning := trace.Start(ctx, "scan", "declared")
	declared, err := ci.Scan(listed)
	scanning.Int("packages", int64(len(listed)))
	scanning.End()
	if err != nil {
		return fmt.Errorf("task %q: %w", t.step.ID, err)
	}
	if *selectFrom != "" {
		var leftTests []string
		if declared, forceCut, leftTests, err = chosenFile.Narrow(declared); err != nil {
			return codedUsage(codeSelectionRefused, err.Error())
		}
		picked := make([]string, len(listed))
		for i, p := range listed {
			picked[i] = p.ImportPath
		}
		block := chosenFile.Block(chosenDigest, fullListing, picked, leftTests)
		chosen = &block
	}
	pkgs := make([]string, len(listed))
	for i, p := range listed {
		pkgs[i] = p.ImportPath
	}
	_, building := trace.Start(ctx, "plan", "build")
	plan, err := ci.Build(ci.Input{Gate: t.gate, Task: t.step.ID, Dir: t.step.Dir, Patterns: t.patterns, Identity: t.identity,
		Packages: pkgs, Declared: declared, Modules: res.modules, CutTests: t.cutTests, Subtests: t.subtests, NoCut: t.nocut, Single: t.singleProcess(), Beside: t.beside(), Times: times, Shards: *shards,
		Overhead: t.overhead, Local: localOverhead(env, t.step.ID), Selection: chosen, Narrowed: narrowed, Run: newPlanRun(env), Ignored: ignoredTests(ctx, t), ForceCut: forceCut})
	building.End()
	if err != nil {
		return err
	}
	_, writing := trace.Start(ctx, "plan", "write")
	data, err := plan.Bytes()
	if err != nil {
		writing.End()
		return err
	}
	path := env.path(*out)
	err = writeFile(path, data)
	writing.End()
	if err != nil {
		return err
	}
	trace.File(ctx, "write", path)
	units := 0
	for _, s := range plan.Shards {
		units += len(s.Units)
	}
	if plan.NoPackages() {
		fmt.Fprintf(stderr, "vtc: task %q: %s\n", t.step.ID, plan.NoPackagesMessage())
	} else if w := emptyShardWarning(*shards, units); w != "" && !*affected && chosen == nil {
		fmt.Fprint(stderr, w)
	}
	if w := lopsidedShardWarning(plan.Shards); w != "" {
		fmt.Fprint(stderr, w)
	}
	if *asJSON {
		if build {
			buildPlan(ctx, t, plan, path, data, stderr)
		}
		if err := printJSON(stdout, newShardPlanDoc(t.step.ID, path, source, plan)); err != nil {
			return err
		}
		return planVerdict(plan)
	}
	fmt.Fprintf(stdout, "plan     %s: %s\n", t.step.ID, plan.Summary())
	fmt.Fprintf(stdout, "times    %s\n", source)
	if chosen != nil {
		fmt.Fprintf(stdout, "selected %s\n", chosen.Line())
	} else if selection != "" {
		fmt.Fprintf(stdout, "affected %s\n", selection)
	}
	for _, s := range plan.Shards {
		fmt.Fprintf(stdout, "shard %d  %s, estimate %s\n", s.Index, plural(len(s.Units), "unit"), estimateLabel(s.EstimateMS))
	}
	fmt.Fprintf(stdout, "written  %s\n", path)
	if build {
		buildPlan(ctx, t, plan, path, data, stdout)
	}
	return planVerdict(plan)
}

func planVerdict(p ci.Plan) error {
	if p.NoPackages() {
		return errFailed
	}
	return nil
}

func warnUnmatched(stderr io.Writer, t ciTarget, listed []ci.TestFiles, modules []ci.Module) {
	if len(listed) == 0 {
		return
	}
	for _, m := range modules {
		if len(m.Packages) == 0 {
			fmt.Fprintf(stderr, "vtc: warning: task %q: %s matched no packages in module %s\n", t.step.ID, strings.Join(t.patterns, " "), m.Dir)
		}
	}
	for _, pattern := range t.patterns {
		if len(modules) == 0 && !slices.ContainsFunc(listed, func(p ci.TestFiles) bool { return slices.Contains(p.Match, pattern) }) {
			fmt.Fprintf(stderr, "vtc: warning: task %q: %s matched no packages\n", t.step.ID, pattern)
		}
	}
}

func readSelection(env Env, from string, t ciTarget) (ci.SelectionFile, string, error) {
	var data []byte
	var err error
	if from == "-" {
		data, err = io.ReadAll(cmp.Or[io.Reader](env.Stdin, os.Stdin))
	} else {
		data, err = os.ReadFile(filepath.Clean(env.path(from)))
	}
	if err != nil {
		return ci.SelectionFile{}, "", codedUsage(codeSelectionRefused, "--select-from: "+err.Error())
	}
	f, err := ci.ParseSelection(data)
	if err == nil {
		err = f.Check(t.step.ID, ci.Splitter, t.identity.Commit)
	}
	if err != nil {
		return ci.SelectionFile{}, "", codedUsage(codeSelectionRefused, err.Error())
	}
	return f, ci.SelectionDigest(data), nil
}

func ciAffected(ctx context.Context, env Env, t ciTarget, base string, force bool) (map[string]bool, string, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return nil, "", err
	}
	g, err := pickGate(cfg, t.gate)
	if err != nil {
		return nil, "", err
	}
	if base == "" {
		if base, err = defaultBase(ctx, env); err != nil {
			return nil, "", err
		}
		if why := nothingNewOnDefault(ctx, env, base); why != "" {
			return nil, fmt.Sprintf("since %s: every package of task %s: %s", base, t.step.ID, why), nil
		}
	}
	sel, err := selectSteps(ctx, env, g, base, force)
	if err != nil {
		return nil, "", err
	}
	if slices.ContainsFunc(sel.skipped, func(s port.Step) bool { return s.ID == t.step.ID }) {
		return map[string]bool{}, fmt.Sprintf("since %s: the change does not reach task %s, so no unit is planned", base, t.step.ID), nil
	}
	units, narrowed := sel.only[t.step.ID]
	if !narrowed {
		return nil, fmt.Sprintf("since %s: every package of task %s%s", base, t.step.ID, notNarrowedWhy(sel, t.step.ID)), nil
	}
	keep := make(map[string]bool, len(units))
	for _, u := range units {
		keep[u] = true
	}
	return keep, fmt.Sprintf("since %s: %s of task %s reached", base, plural(len(keep), "package"), t.step.ID), nil
}

func notNarrowedWhy(sel selected, step string) string {
	if sel.selection == nil {
		return ""
	}
	for _, d := range sel.selection.Steps {
		if d.ID != step || d.Rule == "" {
			continue
		}
		if strings.Contains(d.Rule, "not trusted") {
			return ": " + d.Rule + "; --force-selection narrows it anyway"
		}
		return ": " + d.Rule
	}
	return ""
}

func listTestFiles(ctx context.Context, t ciTarget, dir string) ([]ci.TestFiles, error) {
	out, err := t.runner.Run(ctx, dir, "go", append([]string{"list", gotest.TestFilesJSON}, t.patterns...)...)
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w", strings.Join(t.patterns, " "), err)
	}
	var pkgs []ci.TestFiles
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p ci.TestFiles
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list %s: %w", strings.Join(t.patterns, " "), err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func (env Env) path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(env.Dir, p)
}

func writeFile(path string, data []byte) error {
	if path != "" && os.IsPathSeparator(path[len(path)-1]) {
		return fmt.Errorf("write %s: output path ends in a separator", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func localOverhead(env Env, task string) time.Duration {
	d, ok := env.times().Overhead(task, gotestsplit.Name)
	if !ok {
		return 0
	}
	return d
}

func loadTimes(env Env, task, path string, stderr io.Writer) (timing.File, string, error) {
	explicit := path != ""
	if !explicit {
		path = defaultTimesFile
	}
	full := env.path(path)
	f, err := timing.Read(full)
	switch {
	case err == nil && f.Step != "" && f.Step != task:
		fmt.Fprintf(stderr, "vtc: warning: %s holds the timings of task %q, not %q; planning without them (fix: key the timing cache by task)\n", path, f.Step, task)
		return timing.File{Schema: timing.Schema, Step: task, Splitter: ci.Splitter}, "no timing of this task in " + path, nil
	case err == nil:
		return f, fmt.Sprintf("%d units timed in %s", len(f.Units), path), nil
	case explicit && errors.Is(err, os.ErrNotExist):
		return timing.File{}, "", fmt.Errorf("read timings: %w", err)
	case !errors.Is(err, os.ErrNotExist):
		fmt.Fprintf(stderr, "vtc: warning: %s cannot be read, planning without timings: %v\n", path, err)
		return timing.File{Schema: timing.Schema, Step: task, Splitter: ci.Splitter}, "none: " + path + " is unreadable", nil
	}
	local, err := env.times().Load(task, gotestsplit.Name)
	if err != nil {
		return timing.File{}, "", err
	}
	run := timing.Run{At: time.Unix(0, 0).UTC()}
	for u, d := range local {
		run.Units = append(run.Units, timing.Result{Unit: u, Milliseconds: d.Milliseconds(), Pass: true})
	}
	slices.SortFunc(run.Units, func(a, b timing.Result) int { return strings.Compare(a.Unit, b.Unit) })
	out := timing.File{Schema: timing.Schema, Step: task, Splitter: ci.Splitter}
	if err := out.Record(run); err != nil {
		return timing.File{}, "", err
	}
	return out, fmt.Sprintf("%d units timed by local runs under .vtc/times", len(local)), nil
}

type ciTarget struct {
	gate     string
	step     port.Step
	dir      string
	patterns []string
	flags    string
	cutTests bool
	subtests bool
	nocut    []string
	overhead time.Duration
	runner   gotest.Runner
	identity ci.Identity
	environ  []string
	built    string
	wrapper  []string
	routing  gotestsplit.Routing
	moduleOf map[string]string
	base     gotest.Runner
	id       string

	packageLimit bool
}

func checkPackageLimit(t ciTarget, task string, lanes, workers int) error {
	if !t.packageLimit || lanes < 2 {
		return nil
	}
	return badUsage(fmt.Sprintf("task %q has -p in its flags, which only holds inside one go test command: --workers %d would run %d lanes at once on this machine (fix: drop --workers, or take -p out of the flags)", task, workers, lanes))
}

func buildsAtPlan(s port.Step) bool {
	return s.Split != nil && slices.Equal(s.Split.Options["binaries"], []string{gotestsplit.BinariesBuild})
}

func timeoutScope(s port.Step) string {
	if v := s.Split.Options["timeout-scope"]; len(v) == 1 {
		return v[0]
	}
	return ""
}

func pFlagWords(p string) string {
	if p == "" {
		return ""
	}
	return " -p " + p
}

func ciTask(ctx context.Context, env Env, gateName, id string) (ciTarget, error) {
	t, err := ciTaskBase(ctx, env, gateName, id)
	if err != nil {
		return ciTarget{}, err
	}
	return resolveIdentity(ctx, env, t)
}

func ciTaskBase(ctx context.Context, env Env, gateName, id string) (ciTarget, error) {
	cfg, err := loadConfig(env)
	if err != nil {
		return ciTarget{}, err
	}
	g, err := pickGate(cfg, gateName)
	if err != nil {
		return ciTarget{}, err
	}
	i := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == id })
	if i < 0 {
		return ciTarget{}, codedUsage(codeUnknownTarget, fmt.Sprintf("no task %q in gate %s", id, g.Name))
	}
	s := g.Steps[i]
	if s.Split != nil && (s.Split.By == spec.Name || s.Split.By == spec.Cypress) {
		return ciTarget{}, badUsage(fmt.Sprintf("task %q is split by %s, not go test (fix: vtc spec plan %s --shards n, then vtc spec test and vtc spec check)", id, s.Split.By, id))
	}
	if s.Split == nil || s.Split.By != gotestsplit.Name {
		return ciTarget{}, badUsage(fmt.Sprintf("task %q is not a split go test step (fix: give it split: with by: gotest)", id))
	}
	s, pFlag, err := gotestsplit.CIStep(s)
	if err != nil {
		return ciTarget{}, err
	}
	wrapper, err := gotestsplit.CIWrapper(s)
	if err != nil {
		return ciTarget{}, badUsage(err.Error())
	}
	routing, err := gotestsplit.CIRouting(s)
	if err != nil {
		return ciTarget{}, badUsage(err.Error())
	}
	if _, err := validateSplits(ctx, env, port.Gate{Name: g.Name, Steps: []port.Step{s}}); err != nil {
		return ciTarget{}, err
	}
	flags, err := gotestsplit.Flags(s)
	if err != nil {
		return ciTarget{}, err
	}
	t := ciTarget{gate: g.Name, step: s, dir: filepath.Join(env.Dir, s.Dir), flags: strings.TrimSpace(flags + pFlagWords(pFlag)), patterns: []string{"./..."}, wrapper: wrapper, routing: routing, packageLimit: pFlag != ""}
	if p := s.Split.Options["packages"]; len(p) > 0 {
		t.patterns = p
	}
	t.cutTests = slices.Equal(s.Split.Options["tests"], []string{"true"})
	t.subtests = t.cutTests && !slices.Equal(s.Split.Options["subtests"], []string{"false"})
	t.nocut = s.Split.Options["nocut"]
	if v := s.Split.Options["overhead"]; len(v) == 1 {
		t.overhead, _ = time.ParseDuration(v[0])
	}
	t.environ = slices.Clone(env.Environ)
	for k, v := range s.Env {
		t.environ = append(t.environ, k+"="+v)
	}
	base := gotest.Runner(goCLI{cli: gotestsplit.CLI{Environ: t.environ}, cache: env.cache()})
	t.runner = gotest.WithBuildFlags(base, gotest.BuildFlags(flags))
	t.base = base
	t.id = id
	return t, nil
}

func resolveIdentity(ctx context.Context, env Env, t ciTarget) (ciTarget, error) {
	vars := []string{"GOFLAGS", "GOVERSION", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT", "GOAMD64", "GOARM", "GO386", "GOARM64",
		"GOPPC64", "GOMIPS", "GOMIPS64", "GORISCV64"}
	var out []byte
	var envErr error
	var git schema.Git
	var gitOK bool
	var commit string
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		out, envErr = t.base.Run(ctx, t.dir, "go", append([]string{"env"}, vars...)...)
	}()
	go func() {
		defer wg.Done()
		git, gitOK = env.Registry.Repo.Head(ctx, env.Dir)
	}()
	go func() {
		defer wg.Done()
		if full, err := t.base.Run(ctx, env.Dir, "git", "rev-parse", "--verify", "-q", "HEAD"); err == nil {
			commit = strings.TrimSpace(string(full))
		}
	}()
	wg.Wait()
	if envErr != nil {
		return ciTarget{}, envErr
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for len(lines) < len(vars) {
		lines = append(lines, "")
	}
	goenv := map[string]string{}
	for i, v := range vars {
		goenv[v] = lines[i]
	}
	if !gitOK || git.Tree == "" {
		return ciTarget{}, fmt.Errorf("task %q: a plan needs the content hash of a git tree, and %s has none: %s", t.id, env.Dir, git.TreeError)
	}
	s, wrapper := t.step, t.wrapper
	t.identity = ci.Identity{Commit: commit, Tree: git.Tree, Flags: t.flags, GOFLAGS: strings.Join(strings.Fields(goenv["GOFLAGS"]), " "),
		Toolchain: strings.Join([]string{goenv["GOVERSION"], goenv["GOOS"], goenv["GOARCH"]}, " "), Build: ciBuildEnv(goenv), Tool: toolVersion(), Runner: strings.Join(wrapper, " "), Timeout: timeoutScope(s), Routing: t.routing.Text()}
	t.identity.Toolchain = moduleToolchains(ctx, t, t.identity.Toolchain)
	return t, nil
}

var archLevel = map[string]string{"amd64": "GOAMD64", "arm": "GOARM", "386": "GO386", "arm64": "GOARM64", "ppc64": "GOPPC64",
	"ppc64le": "GOPPC64", "mips": "GOMIPS", "mipsle": "GOMIPS", "mips64": "GOMIPS64", "mips64le": "GOMIPS64", "riscv64": "GORISCV64"}

func ciBuildEnv(goenv map[string]string) string {
	parts := []string{"CGO_ENABLED=" + goenv["CGO_ENABLED"], "GOEXPERIMENT=" + goenv["GOEXPERIMENT"]}
	if level, ok := archLevel[goenv["GOARCH"]]; ok {
		parts = append(parts, level+"="+goenv[level])
	}
	return strings.Join(parts, " ")
}

func toolVersion() string {
	info, _ := debug.ReadBuildInfo()
	return toolVersionOf(Version, info, executableDigest)
}

func toolVersionOf(version string, info *debug.BuildInfo, digest func() string) string {
	release, _, _ := strings.Cut(version, "+")
	v := formatToolVersion(version, info, "")
	if (v != "vtc "+release || cleanModuleVersion(info)) && !strings.HasSuffix(v, "+dirty") {
		return v
	}
	return formatToolVersion(version, info, digest())
}

func cleanModuleVersion(info *debug.BuildInfo) bool {
	if info == nil {
		return false
	}
	v := info.Main.Version
	return v != "" && v != "(devel)" && !strings.HasSuffix(v, "+dirty")
}

func formatToolVersion(version string, info *debug.BuildInfo, exeHash string) string {
	release, _, _ := strings.Cut(version, "+")
	v := "vtc " + release
	if info == nil {
		return withExeHash(v, exeHash)
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if s.Value != "" {
				rev = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "+dirty"
			}
		}
	}
	if rev != "" {
		if dirty != "" {
			return withExeHash(v+" "+rev+dirty, exeHash)
		}
		return v + " " + rev
	}
	if ver := info.Main.Version; ver != "" && ver != "(devel)" && ver != release {
		if strings.HasSuffix(ver, "+dirty") {
			return withExeHash(v+" "+ver, exeHash)
		}
		return v + " " + ver
	}
	return withExeHash(v, exeHash)
}

func withExeHash(v, exeHash string) string {
	if exeHash == "" {
		return v
	}
	return v + " " + exeHash
}

func executableDigest() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return digestFile(path)
}

func digestFile(path string) string {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func cachedNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d cached)", n)
}

func emptyShardWarning(shards, units int) string {
	if units >= shards {
		return ""
	}
	return fmt.Sprintf("vtc: warning: --shards %d is above the %d units, so %s will be empty\n", shards, units, plural(shards-units, "shard"))
}

const failLogLines = 3

func logTail(path string, n int) []string {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "$ ") {
			lines = append(lines, truncateLine(l, 300))
		}
	}
	return lines[max(len(lines)-n, 0):]
}

func truncateLine(l string, n int) string {
	if len(l) <= n {
		return l
	}
	return l[:n] + "..."
}

const lopsidedShardFactor = 2

func lopsidedShardWarning(shards []ci.Shard) string {
	var est []int64
	for _, s := range shards {
		if s.EstimateMS > 0 {
			est = append(est, s.EstimateMS)
		}
	}
	if len(est) < 3 {
		return ""
	}
	slices.Sort(est)
	median, longest := est[(len(est)-1)/2], est[len(est)-1]
	if longest <= median*lopsidedShardFactor {
		return ""
	}
	for _, s := range shards {
		if s.EstimateMS == longest {
			return fmt.Sprintf("vtc: warning: shard %d is estimated at %s, more than %dx the median %s: the plan could not cut its biggest unit or the times are stale\n",
				s.Index, estimateLabel(longest), lopsidedShardFactor, estimateLabel(median))
		}
	}
	return ""
}

func ciTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) (err error) {
	c := testCommand
	fs := flagSet(c)
	planPath := fs.String("plan", defaultPlanFile, "")
	shardText := fs.String("shard", "", "")
	out := fs.String("out", "", "")
	withCover := fs.Bool("cover", false, "")
	flakyN := fs.Int("flaky", 0, "")
	flakyPass := fs.Bool("flaky-pass", false, "")
	workers := fs.Int("workers", 1, "")
	junitOut := fs.String("junit", "", "")
	summaryOut := fs.String("summary", "", "")
	resultsPath := fs.String("results", "", "")
	gate := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("test takes no arguments: vtc test --plan <file> --shard <i>")
	}
	shard, err := strconv.Atoi(*shardText)
	if err != nil || shard < 0 {
		return badUsage("--shard takes the index of a shard, from 0")
	}
	if *flakyN < 0 || (*flakyPass && *flakyN == 0) {
		return badUsage("--flaky takes a count of at least 1, and --flaky-pass needs --flaky")
	}
	if *workers < 1 {
		return badUsage("--workers takes a count of at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	reports := shardReportPaths{junit: reportPath(env, *junitOut), summary: reportPath(env, *summaryOut)}
	if repo, ok := env.Registry.Repo.(gitrepo.Repo); ok {
		repo.Omit = reports.omitted(env.Dir, env.path(*out), reportPath(env, *resultsPath))
		env.Registry.Repo = repo
	}
	_, reading := trace.Start(ctx, "plan", "read")
	data, err := os.ReadFile(filepath.Clean(env.path(*planPath)))
	if err != nil {
		reading.End()
		return err
	}
	trace.File(ctx, "read", env.path(*planPath))
	plan, err := ci.ParsePlan(data)
	reading.End()
	if err != nil {
		return err
	}
	trace.Note(ctx, "workers", int64(*workers))
	invs, err := plan.Invocations(shard)
	if err != nil {
		return badUsage(err.Error())
	}
	lanes, err := plan.Lanes(shard, *workers, runtime.GOMAXPROCS(0))
	if err != nil {
		return badUsage(err.Error())
	}
	oversubscribe(lanes, *workers, runtime.GOMAXPROCS(0), plan.Identity.GOFLAGS)
	reported := false
	defer func() {
		if err == nil || errors.Is(err, errFailed) || reported {
			return
		}
		verdict := "FAIL (shard did not finish)"
		gaps := []junit.Gap{{Name: fmt.Sprintf("shard %d", shard), Message: err.Error()}}
		if werr := writeShardReports(plan, ci.Record{Shard: shard, Of: len(plan.Shards)}, nil, verdict, junit.Options{Gaps: gaps}, reports); werr != nil {
			fmt.Fprintf(stderr, "vtc: shard %d: report: %v\n", shard, werr)
		}
	}()
	tctx, tasking := trace.Start(ctx, "config", "ci-task")
	t, err := ciTask(tctx, env, cmp.Or(*gate, plan.Gate), plan.Task)
	tasking.End()
	if err != nil {
		return err
	}
	t.moduleOf = plan.ModuleDirs()
	if t.modular() && *flakyN > 0 {
		return badUsage("--flaky is not supported for a task with modules yet: it reruns failed tests from one directory (fix: drop --flaky, or rerun the failed test by hand)")
	}
	t.identity = adoptPlannedTree(ctx, env, t.identity, plan.Identity)
	if d := t.identity.Diff(plan.Identity); len(d) > 0 {
		return identityRefusal(shard, d)
	}
	if err := ignoredRefusal(shard, plan.IgnoredTests, ignoredTests(ctx, t)); err != nil {
		return err
	}
	if err := checkPackageLimit(t, plan.Task, len(lanes), *workers); err != nil {
		return err
	}
	t.built = trustedBuild(env.path(*planPath), data, t.flags, *withCover, stderr)
	dir := *out
	if dir == "" {
		dir = filepath.Join(defaultShardDir, strconv.Itoa(shard))
	}
	dir = env.path(dir)
	if err := cleanRecord(dir); err != nil {
		return err
	}
	kept, err := restoreResults(t, reportPath(env, *resultsPath), *withCover, stdout, stderr)
	if err != nil {
		return err
	}
	rec := ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: plan.Task, Shard: shard, Of: len(plan.Shards), Identity: t.identity, Cover: *withCover, FlakyPass: *flakyPass}
	use := &shardUse{}
	start := env.Now()
	rctx, running := trace.Start(ctx, "shard", "run")
	running.Int("lanes", int64(len(lanes)))
	stream, parts, err := runShard(rctx, env, t, lanes, dir, shard, *withCover, &rec, use)
	running.End()
	if err != nil {
		return err
	}
	wall := env.Now().Sub(start)
	rec.WallMS = wall.Milliseconds()
	together, err := rerunTogether(ctx, env, t, ci.FailedApart(plan, shard, rec.StepStreams, rec.ExitCodes), &rec, parts, dir, stderr)
	if err != nil {
		return err
	}
	if len(together) > 0 {
		stream = slices.Concat(rec.StepStreams...)
	}
	rec.WallMS = env.Now().Sub(start).Milliseconds()
	_, merging := trace.Start(ctx, "report", "stream")
	rec.StreamSHA = ci.StreamDigest(stream)
	if err := writeFile(filepath.Join(dir, ci.StreamFile), stream); err != nil {
		merging.End()
		return err
	}
	trace.File(ctx, "write", filepath.Join(dir, ci.StreamFile))
	parsed, err := ci.ReadStream(stream)
	merging.End()
	if err != nil {
		return err
	}
	parsed.KeepWhole(together)
	rec.Released = together
	reportStream := stream
	if owned, ok := ci.OwnedSteps(plan, rec.StepStreams, rec.ExitCodes); ok {
		passed, err := rerunWhole(ctx, env, t, ci.OwnedUnits(owned), dir, shard, stderr)
		if err != nil {
			return err
		}
		parsed.Resolve(passed)
		rec.Released = parsed.ReleasedUnits()
		ci.Forgive(owned, rec.Released, rec.ExitCodes)
		reportStream = parsed.Released(stream)
	}
	rec.Packages, rec.Tests, rec.Failed, rec.Died = parsed.Packages, parsed.Tests, parsed.Failed, parsed.Died
	rec.Passed = !plan.NoPackages() && len(parsed.Failed) == 0 && !slices.ContainsFunc(rec.ExitCodes, func(c int) bool { return c != 0 })
	if *withCover {
		if err := mergeParts(ctx, parts, filepath.Join(dir, ci.CoverFile)); err != nil {
			fmt.Fprintf(stderr, "vtc: shard %d: coverage: %v\n", shard, err)
			rec.Passed = false
		}
	}
	rec.Subtests = parsed.PlannedSubtests(plan)
	if rec.Passed {
		if rec.Gone, err = confirmGone(ctx, env, t, plan, rec, dir, stderr); err != nil {
			return err
		}
	}
	times, err := parsed.ShardTimes(plan, shard, env.Now().UTC(), t.cutTests, wall, rec.Lanes, t.host(len(lanes), use))
	if err != nil {
		return err
	}
	if err := timing.Write(filepath.Join(dir, ci.TimesFile), times); err != nil {
		return err
	}
	trace.File(ctx, "write", filepath.Join(dir, ci.TimesFile))
	if !rec.Passed && *flakyN > 0 {
		rep, err := flaky.Recheck(ctx, []io.Reader{bytes.NewReader(reportStream)}, flaky.Options{Root: t.dir, Flags: strings.Fields(t.flags), Repeats: *flakyN, Now: env.Now, Env: t.environ})
		if err != nil {
			return err
		}
		rec.Flaky = &rep
		fmt.Fprint(stdout, rep.Text())
		if *flakyPass && ci.FlakyOnly(&rep) {
			if rec.Reran, err = rerunTestMains(ctx, env, t, plan, invs, rec, shard); err != nil {
				return err
			}
		}
	}
	if err := kept.save(ctx, env, t, &rec, dir); err != nil {
		fmt.Fprintf(stderr, "vtc: warning: shard %d: its results are not kept for later runs: %v\n", shard, err)
	}
	encoded, err := rec.Bytes()
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(dir, ci.RecordFile), encoded); err != nil {
		return err
	}
	trace.File(ctx, "write", filepath.Join(dir, ci.RecordFile))
	writeShardRecord(ctx, env, cmp.Or(*gate, plan.Gate), plan, rec, stream, start, use, stderr)
	accepted, why := ci.Accepted(plan, rec)
	verdict := "PASS"
	switch {
	case rec.Passed:
	case accepted:
		verdict = "PASS by --flaky-pass (every failure was labelled flaky or passes-alone)"
	case rec.FlakyPass:
		verdict = "FAIL (--flaky-pass refused: " + why + ")"
	default:
		verdict = "FAIL"
	}
	fmt.Fprintf(stdout, "shard %d of %d: %s in %s, %s%s; record %s\n", shard, len(plan.Shards), verdict, textDuration(rec.WallMS), plural(len(rec.Packages), "package"), cachedNote(parsed.Cached()), dir)
	if plan.NoPackages() {
		fmt.Fprintf(stdout, "error    %s\n", plan.NoPackagesMessage())
	}
	if plan.NothingAffected() {
		fmt.Fprintf(stdout, "nothing affected: %s\n", plan.Narrowed)
	}
	for _, f := range rec.Failed {
		fmt.Fprintf(stdout, "fail     %s\n", f)
	}
	if !rec.Passed {
		if len(rec.Failed) == 0 {
			for _, l := range logTail(filepath.Join(dir, ci.LogFile), failLogLines) {
				fmt.Fprintf(stdout, "error    %s\n", l)
			}
		}
		fmt.Fprintf(stdout, "log      %s\n", filepath.Join(dir, ci.LogFile))
	}
	reported = true
	reportErr := writeShardReports(plan, rec, reportStream, verdict, shardOptions(plan, rec, accepted), reports)
	if !accepted {
		if reportErr != nil {
			fmt.Fprintf(stderr, "vtc: shard %d: report: %v\n", shard, reportErr)
		}
		return errFailed
	}
	return reportErr
}

func reportPath(env Env, flag string) string {
	if flag == "" {
		return ""
	}
	return env.path(flag)
}

type shardReportPaths struct{ junit, summary string }

func (r shardReportPaths) omitted(root string, extra ...string) []string {
	var out []string
	for _, p := range append([]string{r.junit, r.summary}, extra...) {
		if p == "" {
			continue
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func untrackedDigest(path string) string {
	fi, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	h := sha256.New()
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(path)
		if err != nil {
			return ""
		}
		h.Write([]byte(target))
	case fi.Mode().IsRegular():
		f, err := os.Open(filepath.Clean(path))
		if err != nil {
			return ""
		}
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil {
			return ""
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func untrackedDigests(env Env, paths []string) map[string]string {
	out := make(map[string]string, len(paths))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(1, runtime.GOMAXPROCS(0)))
	for _, p := range paths {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			d := untrackedDigest(env.path(p))
			<-slots
			mu.Lock()
			out[p] = d
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func recordUntracked(ctx context.Context, env Env, id ci.Identity) ci.Identity {
	repo, ok := env.Registry.Repo.(gitrepo.Repo)
	if !ok {
		return id
	}
	paths, err := repo.Untracked(ctx, env.Dir)
	if err != nil || len(paths) == 0 {
		return id
	}
	files := untrackedDigests(env, paths)
	repo.Omit = slices.Concat(repo.Omit, paths)
	git, ok := repo.Head(ctx, env.Dir)
	if !ok || git.Tree == "" {
		return id
	}
	id.Base, id.Untracked = git.Tree, files
	return id
}

func adoptPlannedTree(ctx context.Context, env Env, id, planned ci.Identity) ci.Identity {
	repo, ok := env.Registry.Repo.(gitrepo.Repo)
	if id.Tree == planned.Tree || planned.Base == "" || !ok {
		return id
	}
	own := repo.Omit
	repo.Omit = slices.Concat(own, slices.Collect(maps.Keys(planned.Untracked)))
	git, ok := repo.Head(ctx, env.Dir)
	if !ok || git.Tree != planned.Base {
		return id
	}
	var checked []string
	for p := range planned.Untracked {
		if !slices.ContainsFunc(own, func(o string) bool { return p == o || strings.HasPrefix(p, o+"/") }) {
			checked = append(checked, p)
		}
	}
	for p, got := range untrackedDigests(env, checked) {
		if got != planned.Untracked[p] {
			return id
		}
	}
	id.Tree = planned.Tree
	return id
}

func shardOptions(p ci.Plan, rec ci.Record, accepted bool) junit.Options {
	opts := junit.Options{Flaky: accepted && !rec.Passed}
	pkgs, tests := ci.Unrun(p, rec)
	for _, pkg := range pkgs {
		opts.Gaps = append(opts.Gaps, junit.Gap{Name: pkg, Message: fmt.Sprintf("planned package reported no result in shard %d", rec.Shard)})
	}
	for _, t := range tests {
		opts.Gaps = append(opts.Gaps, junit.Gap{Name: t, Message: fmt.Sprintf("planned test did not run in shard %d", rec.Shard)})
	}
	if p.NoPackages() {
		opts.Gaps = append(opts.Gaps, junit.Gap{Name: p.Task, Message: p.NoPackagesMessage()})
	}
	return opts
}

func writeShardReports(p ci.Plan, rec ci.Record, stream []byte, verdict string, opts junit.Options, paths shardReportPaths) error {
	streams := func() []junit.Stream {
		if stream == nil {
			return nil
		}
		return []junit.Stream{{Name: fmt.Sprintf("shard %d", rec.Shard), Reader: bytes.NewReader(stream)}}
	}
	if paths.junit == "" && paths.summary == "" {
		return nil
	}
	var errs []error
	report, unread := junit.Read(opts, streams()...)
	if paths.junit != "" {
		err := unread
		if err == nil {
			err = writeAtomic(paths.junit, report.XML())
		}
		errs = append(errs, err)
	}
	if paths.summary != "" {
		md := fmt.Sprintf("## vtc test: %s, shard %d of %d\n\n**%s** in %s, estimate %s\n\n", p.Task, rec.Shard, rec.Of, verdict, textDuration(rec.WallMS), estimateLabel(estimate(p, rec.Shard)))
		if p.Selection != nil {
			md += p.Selection.Line() + "\n\n"
		}
		md += markdownOf(report, unread)
		errs = append(errs, writeAtomic(paths.summary, []byte(md)))
	}
	return errors.Join(errs...)
}

func markdownOf(r junit.Report, unread error) string {
	if unread != nil {
		return unread.Error() + "\n"
	}
	return r.Markdown()
}

func cleanRecord(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	stale, _ := filepath.Glob(filepath.Join(dir, "cover-*.out"))
	parts, _ := filepath.Glob(filepath.Join(dir, "test-*.json"))
	laneLogs, _ := filepath.Glob(filepath.Join(dir, "test-lane-*.log"))
	reruns, _ := filepath.Glob(filepath.Join(dir, "nocut-*"))
	stale = append(stale, parts...)
	stale = append(stale, laneLogs...)
	stale = append(stale, reruns...)
	for _, f := range append(stale, ci.RecordFile, ci.StreamFile, ci.CoverFile, ci.TimesFile, ci.LogFile, ci.ResultsFile) {
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func shardCommand(t ciTarget, inv ci.Invocation, extra []string) string {
	if t.wrapper != nil {
		return inv.WrapperCommand(t.wrapper, t.flags, extra...)
	}
	command := inv.Command(t.flags, extra...)
	if t.built == "" && !pinnedToGo(t.step) && !writesCoverProfile(extra) && (pinnedToEngine(t.step) || vxengine.Selected(t.environ)) {
		return engineCommand(command)
	}
	return builtCommand(command, t.built)
}

func writesCoverProfile(extra []string) bool {
	return slices.ContainsFunc(extra, func(w string) bool { return strings.HasPrefix(w, "-coverprofile=") })
}

func engineCommand(command string) string {
	rest, ok := strings.CutPrefix(command, "go test ")
	if !ok {
		return command
	}
	return ci.Quote(self()) + " go-test " + gotestsplit.EngineWord + " " + rest
}

func runShard(ctx context.Context, env Env, t ciTarget, lanes []ci.Lane, dir string, shard int, withCover bool, rec *ci.Record, use *shardUse) ([]byte, []string, error) {
	ex, ok := env.Registry.Executors["local"]
	if !ok {
		return nil, nil, errors.New("no local executor")
	}
	runner := newStepRunner(env, ex, port.RunDir{Path: dir})
	runner.gate = "ci"
	defer runner.pruneSlots()
	var steps []port.Step
	var laneTracks [][][]int
	var results, parts, stepDirs []string
	var launch [][]int
	built := map[int]string{}
	for _, lane := range lanes {
		var tracks [][]int
		planned := t.tracks(lane, len(lanes) == 1)
		order := launchOrder(planned)
		for ti, track := range planned {
			first := len(steps)
			for _, run := range t.routeAll(track) {
				k := len(steps)
				var extra []string
				if withCover {
					part := filepath.Join(dir, fmt.Sprintf("cover-%d.out", k))
					parts = append(parts, part)
					extra = append(extra, "-coverprofile="+part)
				}
				results = append(results, filepath.Join(dir, fmt.Sprintf("test-%d.json", k)))
				steps = append(steps, port.Step{
					ID:      fmt.Sprintf("%s#shard%d.%d", t.step.ID, shard, k),
					Run:     []string{shardCommand(run.target(t), run.inv, append(extra, run.flags...)) + ` > "$VTC_RESULTS"`},
					Env:     run.env(t.step.Env),
					Timeout: t.step.Timeout,
				})
				stepDirs = append(stepDirs, filepath.Join(t.dir, run.dir))
			}
			if ti != order[len(order)-1] && len(steps) > first {
				mark := filepath.Join(dir, fmt.Sprintf("built-%d", first))
				if command, ok := markBuilt(steps[first].Run[0], mark); ok {
					steps[first].Run[0], built[first] = command, mark
				}
			}
			ks := make([]int, len(steps)-first)
			for i := range ks {
				ks[i] = first + i
			}
			tracks = append(tracks, ks)
		}
		laneTracks, launch = append(laneTracks, tracks), append(launch, order)
	}
	if err := runner.scripts(steps); err != nil {
		return nil, nil, err
	}
	if len(steps) > 0 {
		rec.ExitCodes = make([]int, len(steps))
	}
	if use != nil {
		*use = *newShardUse(len(steps))
	}
	var logs []string
	laneLogs := make([][]string, len(lanes))
	units := make([][]string, len(lanes))
	if len(lanes) > 0 {
		rec.Lanes = make([]ci.LaneRun, len(lanes))
	}
	for li, lane := range lanes {
		units[li] = lane.Units()
		for ti := range laneTracks[li] {
			name := fmt.Sprintf("test-lane-%d.log", li)
			if ti > 0 {
				name = fmt.Sprintf("test-lane-%d-%d.log", li, ti)
			}
			laneLogs[li] = append(laneLogs[li], filepath.Join(dir, name))
		}
		logs = append(logs, laneLogs[li]...)
	}
	now := env.Now
	if now == nil {
		now = time.Now
	}
	errs := make([]error, len(lanes))
	inherit := len(lanes) == 1
	runTrack := func(ctx context.Context, ks []int, log string, beside bool) error {
		for _, k := range ks {
			if err := ctx.Err(); err != nil {
				return err
			}
			var tmp stepTmp
			if !inherit {
				var err error
				if tmp, err = runner.takeTmp(steps[k], steps[k].ID); err != nil {
					return err
				}
			}
			sctx, stepping := trace.Start(ctx, "step", steps[k].ID)
			o := ex.Execute(sctx, port.Invocation{Step: steps[k], Dir: stepDirs[k], Log: log, TmpDir: tmp.path, Hold: tmp.hold(), Shared: tmp.base != "", Results: results[k], InheritTmp: inherit, Beside: beside})
			stepping.Int("exit", int64(o.ExitCode))
			stepping.End()
			if !inherit {
				runner.dropTmp(tmp, tmp.base != "" && o.Status == schema.StatusPassed)
			}
			code := o.ExitCode
			if o.Status != schema.StatusPassed && code == 0 {
				code = -1
			}
			rec.ExitCodes[k] = code
			use.add(k, o)
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		return nil
	}
	var wg sync.WaitGroup
	for li, tracks := range laneTracks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, laning := trace.Start(ctx, "lane", t.step.ID)
			laning.Int("lane", int64(li))
			defer laning.End()
			start := now()
			defer func() {
				rec.Lanes[li] = ci.LaneRun{Units: units[li], WallMS: now().Sub(start).Milliseconds()}
			}()
			trackErrs := make([]error, len(tracks))
			slots := make(chan struct{}, shardPackageFactor*runtime.GOMAXPROCS(0))
			var beside sync.WaitGroup
			for _, ti := range launch[li] {
				ks := tracks[ti]
				beside.Add(1)
				slots <- struct{}{}
				over := make(chan struct{})
				go func() {
					defer beside.Done()
					defer func() { <-slots }()
					defer close(over)
					trackErrs[ti] = runTrack(ctx, ks, laneLogs[li][ti], len(tracks) > 1)
				}()
				if len(ks) > 0 && built[ks[0]] != "" {
					awaitBuilt(built[ks[0]], over)
				}
			}
			beside.Wait()
			errs[li] = cmp.Or(trackErrs...)
		}()
	}
	wg.Wait()
	var first error
	for _, err := range errs {
		if err != nil {
			first = err
			break
		}
	}
	var log bytes.Buffer
	wrote := false
	for _, path := range logs {
		data, err := os.ReadFile(filepath.Clean(path))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		wrote = true
		log.Write(data)
		if err := os.Remove(path); err != nil && first == nil {
			first = err
		}
	}
	if wrote {
		if err := writeFile(filepath.Join(dir, ci.LogFile), log.Bytes()); err != nil && first == nil {
			first = err
		}
	}
	var all bytes.Buffer
	for _, path := range results {
		data, err := os.ReadFile(filepath.Clean(path))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			rec.StepStreams = append(rec.StepStreams, nil)
			if first == nil {
				return nil, nil, err
			}
			continue
		}
		rec.StepStreams = append(rec.StepStreams, data)
		all.Write(data)
		_ = os.Remove(path)
	}
	if first != nil {
		return all.Bytes(), parts, first
	}
	return all.Bytes(), parts, nil
}

func rerunTestMains(ctx context.Context, env Env, t ciTarget, plan ci.Plan, invs []ci.Invocation, rec ci.Record, shard int) (map[string]string, error) {
	var again []ci.Invocation
	for _, res := range rec.Packages {
		if res.Result == "pass" || res.Result == "skip" || !slices.Contains(plan.TestMain, res.Name) {
			continue
		}
		for _, inv := range invs {
			if slices.Contains(inv.Packages, res.Name) {
				again = append(again, ci.Invocation{Packages: []string{res.Name}, Run: inv.Run, Skip: inv.Skip})
			}
		}
	}
	if len(again) == 0 {
		return nil, nil
	}
	tmp, err := os.MkdirTemp(env.temp(), "vtc-rerun-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	var scratch ci.Record
	stream, _, err := runShard(ctx, env, t, []ci.Lane{{Invocations: again}}, tmp, shard, false, &scratch, nil)
	if err != nil {
		return nil, err
	}
	parsed, err := ci.ReadStream(stream)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, res := range parsed.Packages {
		out[res.Name] = res.Result
	}
	for i, inv := range again {
		if scratch.ExitCodes[i] != 0 || slices.Contains(parsed.Died, inv.Packages[0]) {
			out[inv.Packages[0]] = "fail"
		}
	}
	return out, nil
}

func mergeParts(ctx context.Context, parts []string, out string) error {
	var found []string
	for _, p := range parts {
		if _, err := os.Stat(p); err == nil {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return writeFile(out, nil)
	}
	prof, err := cover.MergePaths(ctx, found)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := cover.Format(&buf, prof); err != nil {
		return err
	}
	for _, p := range found {
		_ = os.Remove(p)
	}
	return writeFile(out, buf.Bytes())
}

func usableTimes(paths, args []string, task string, stderr io.Writer) ([]string, error) {
	type input struct {
		arg, path, step string
		record          bool
	}
	var ok []input
	for i, p := range paths {
		step, err := timing.ReadStep(p)
		if err != nil {
			fmt.Fprintf(stderr, "vtc: warning: skipped %s: %v\n", args[i], err)
			continue
		}
		ok = append(ok, input{arg: args[i], path: p, step: step, record: filepath.Base(p) == ci.TimesFile && filepath.Base(args[i]) != ci.TimesFile})
	}
	if task == "" {
		count := map[string]int{}
		for _, in := range ok {
			if in.step != "" {
				weight := 1
				if in.record {
					weight = len(ok) + 1
				}
				count[in.step] += weight
			}
		}
		tie := false
		for _, step := range slices.Sorted(maps.Keys(count)) {
			switch {
			case task == "" || count[step] > count[task]:
				task, tie = step, false
			case count[step] == count[task]:
				tie = true
			}
		}
		if tie {
			return nil, badUsage("the inputs hold the timings of several tasks equally; name the one to merge with --task")
		}
	}
	var out []string
	for _, in := range ok {
		if task != "" && in.step != task {
			fmt.Fprintf(stderr, "vtc: warning: skipped %s: timings of task %q, merging task %q\n", in.arg, in.step, task)
			continue
		}
		out = append(out, in.path)
	}
	return out, nil
}

func timesCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c := timesCommand
	if len(args) == 0 || (args[0] != "merge" && !strings.HasPrefix(args[0], "-")) {
		return badUsage("times takes merge: vtc times merge <file|record dir...> --out <file>")
	}
	if args[0] == "merge" {
		args = args[1:]
	}
	fs := flagSet(c)
	out := fs.String("out", defaultTimesFile, "")
	keepPlans := fs.Int("keep-plans", timing.DefaultKeepPlans, "")
	task := fs.String("task", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) == 0 {
		return badUsage("times merge needs at least one timing file or shard record directory")
	}
	if *keepPlans < 1 {
		return badUsage("--keep-plans must be at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	paths := make([]string, len(positional))
	for i, p := range positional {
		paths[i] = env.path(p)
		if info, err := os.Stat(paths[i]); err == nil && info.IsDir() {
			paths[i] = filepath.Join(paths[i], ci.TimesFile)
		}
	}
	path := env.path(*out)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	var usable []string
	var merged timing.File
	var pruned []string
	err = timing.Update(path, func() (timing.File, bool, error) {
		var err error
		if usable, err = usableTimes(paths, positional, *task, stderr); err != nil || len(usable) == 0 {
			return timing.File{}, false, err
		}
		if merged, err = timing.Merge(usable...); err != nil {
			return timing.File{}, false, err
		}
		pruned = merged.Prune(*keepPlans)
		return merged, true, nil
	})
	if err != nil {
		return err
	}
	if len(usable) == 0 {
		fmt.Fprintln(stderr, "vtc: warning: no readable timing file among the inputs; nothing written")
		return nil
	}
	fmt.Fprintf(stdout, "times    %d units from %s written to %s\n", len(merged.Units), plural(len(usable), "file"), path)
	if len(pruned) > 0 {
		fmt.Fprintf(stdout, "pruned   %s that no plan listed in the last %d plans\n", plural(len(pruned), "unit"), *keepPlans)
	}
	return nil
}

type shardFiles struct {
	rec    ci.Record
	dir    string
	stream []byte
}

func ciCheckCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := checkCommand
	fs := flagSet(c)
	junitOut := fs.String("junit", "", "")
	summaryOut := fs.String("summary", "", "")
	coverOut := fs.String("cover", "", "")
	resultsPath := fs.String("results", "", "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) < 1 {
		return badUsage("check takes a plan and the shard records: vtc check <plan> <record...>")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Clean(env.path(positional[0])))
	if err != nil {
		return err
	}
	plan, err := ci.ParsePlan(data)
	if err != nil {
		return err
	}
	var read []shardFiles
	var unreadable []string
	for _, p := range positional[1:] {
		s, err := ciReadShard(env.path(p))
		if err != nil {
			unreadable = append(unreadable, err.Error())
			continue
		}
		read = append(read, s)
	}
	recs := make([]ci.Record, len(read))
	for i, s := range read {
		recs[i] = s.rec
	}
	v := ci.Check(plan, ci.ID(data), recs)
	shards := make([]shardFiles, 0, len(v.Kept))
	for _, i := range v.Kept {
		shards = append(shards, read[i])
	}
	for _, u := range unreadable {
		v.Complete = false
		v.Problems = append(v.Problems, u)
	}
	streams := func() []junit.Stream {
		out := make([]junit.Stream, len(shards))
		for i, s := range shards {
			out[i] = junit.Stream{Name: fmt.Sprintf("shard %d", s.rec.Shard), Reader: bytes.NewReader(ci.ReleasedEvents(s.stream, s.rec.Released))}
		}
		return out
	}
	if *coverOut != "" {
		if err := mergeCover(ctx, shards, env.path(*coverOut)); err != nil {
			v.Complete = false
			v.Problems = append(v.Problems, "coverage: "+err.Error())
		}
	}
	var report junit.Report
	var unread error
	if *junitOut != "" || *summaryOut != "" {
		report, unread = junit.Read(junit.Options{}, streams()...)
	}
	if *junitOut != "" {
		if unread != nil {
			return unread
		}
		if err := writeFile(env.path(*junitOut), report.WithGaps(checkGaps(plan, v)).XML()); err != nil {
			return err
		}
	}
	text := checkText(plan, shards, v)
	if *resultsPath != "" {
		note, err := joinResults(env, plan, ci.ID(data), env.path(*resultsPath), shards)
		if err != nil {
			note = err.Error()
		}
		text = "results  " + note + "\n" + text
	}
	if *summaryOut != "" {
		md := checkMarkdown(plan, shards, v) + "\n" + markdownOf(report, unread)
		if err := writeFile(env.path(*summaryOut), []byte(md)); err != nil {
			return err
		}
	}
	if *asJSON {
		if err := printJSON(stdout, newCheckDoc(plan, shards, v)); err != nil {
			return err
		}
	} else {
		fmt.Fprint(stdout, text)
	}
	if !v.OK() {
		return errFailed
	}
	return nil
}

func ciReadShard(path string) (shardFiles, error) {
	dir := path
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		dir = filepath.Dir(path)
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(dir, ci.RecordFile)))
	if errors.Is(err, os.ErrNotExist) {
		return shardFiles{}, fmt.Errorf("%s: no %s: the shard was killed before it finished, or its upload is incomplete", dir, ci.RecordFile)
	}
	if err != nil {
		return shardFiles{}, fmt.Errorf("%s: %w", dir, err)
	}
	rec, err := ci.ParseRecord(data)
	if err != nil {
		return shardFiles{}, fmt.Errorf("%s: %s is not a complete record (truncated or corrupt): %w", dir, ci.RecordFile, err)
	}
	stream, err := os.ReadFile(filepath.Clean(filepath.Join(dir, ci.StreamFile)))
	if err != nil {
		return shardFiles{}, fmt.Errorf("%s: shard %d: its %s is missing: %w", dir, rec.Shard, ci.StreamFile, err)
	}
	if got := ci.StreamDigest(stream); got != rec.StreamSHA {
		return shardFiles{}, fmt.Errorf("%s: shard %d: %s does not match its record (truncated or replaced)", dir, rec.Shard, ci.StreamFile)
	}
	return shardFiles{rec: rec, dir: dir, stream: stream}, nil
}

func mergeCover(ctx context.Context, shards []shardFiles, out string) error {
	var paths []string
	for _, s := range shards {
		if !s.rec.Cover {
			return fmt.Errorf("shard %d ran without --cover", s.rec.Shard)
		}
		p := filepath.Join(s.dir, ci.CoverFile)
		if info, err := os.Stat(p); err != nil {
			return err
		} else if info.Size() > 0 {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return cover.ErrNoProfiles
	}
	prof, err := cover.MergePaths(ctx, paths)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := cover.Format(&buf, prof); err != nil {
		return err
	}
	return writeFile(out, buf.Bytes())
}

func verdictWord(p ci.Plan, v ci.Verdict) string {
	switch {
	case p.NoPackages():
		return "FAIL: the patterns of the task matched no packages, so no test ran"
	case v.OK() && p.NothingAffected():
		return "PASS, NOTHING AFFECTED: " + p.Narrowed + "; no test ran"
	case v.OK() && p.Selection != nil && p.Selection.Empty:
		return "NOTHING SELECTED: the selection named no unit, so no test ran and nothing passed"
	case !v.Complete && !slices.ContainsFunc(v.Problems, func(p string) bool { return !strings.HasPrefix(p, "coverage: ") }):
		return "FAIL: the plan ran completely, but the coverage profiles cannot be merged"
	case !v.Complete:
		return "FAIL: the shards did not run the plan exactly once"
	case !v.Passed:
		return "FAIL: the plan ran completely and a shard failed"
	case len(v.Flaky) > 0:
		return "PASS by --flaky-pass: complete, and the only failures were labelled flaky or passes-alone"
	default:
		return "PASS: every planned unit ran exactly once and passed"
	}
}

func identityRefusal(shard int, diff []string) error {
	fix := "fix: pin the same Go, GOFLAGS, CGO_ENABLED and vtc on every job, check out the planned commit, and keep plan files under .vtc/"
	for _, d := range diff {
		if strings.HasPrefix(d, "tool:") {
			fix += "; a tool mismatch usually means one binary was built without vcs data: pass -buildvcs"
			break
		}
	}
	shown := make([]string, len(diff))
	for i, d := range diff {
		shown[i] = d
		if strings.HasPrefix(d, "GOFLAGS:") {
			shown[i] = "GOFLAGS: differs from the plan (values withheld)"
		}
	}
	return codedError{code: codeShardRefused,
		err:    fmt.Errorf("shard %d refused: this machine does not match the plan: %s (%s)", shard, strings.Join(diff, "; "), fix),
		public: fmt.Sprintf("shard %d refused: this machine does not match the plan: %s (%s)", shard, strings.Join(shown, "; "), fix)}
}

func checkGaps(p ci.Plan, v ci.Verdict) []junit.Gap {
	var gaps []junit.Gap
	if p.NoPackages() {
		gaps = append(gaps, junit.Gap{Name: p.Task, Message: p.NoPackagesMessage()})
	}
	for _, i := range v.MissingShards {
		gaps = append(gaps, junit.Gap{Name: fmt.Sprintf("shard %d", i), Message: fmt.Sprintf("shard %d: no record", i)})
	}
	for _, u := range v.Missing {
		gaps = append(gaps, junit.Gap{Name: u, Message: u + " ran in no shard"})
	}
	return gaps
}

func checkText(p ci.Plan, shards []shardFiles, v ci.Verdict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "check    %s: %s, %s\n", p.Task, plural(len(p.Shards), "planned shard"), plural(len(shards), "record"))
	for _, s := range shards {
		state := shardState(p, v, s.rec.Shard, "FAIL", "pass by --flaky-pass")
		fmt.Fprintf(&b, "shard %d  %s in %s (estimate %s)\n", s.rec.Shard, state, textDuration(s.rec.WallMS), estimateLabel(estimate(p, s.rec.Shard)))
	}
	for _, r := range v.Retried {
		fmt.Fprintf(&b, "retried  shard %d: the same record twice, counted once\n", r)
	}
	for _, pr := range v.Problems {
		fmt.Fprintf(&b, "problem  %s\n", pr)
	}
	if n := len(v.Gone); n > 0 {
		fmt.Fprintf(&b, "gone     %s planned from earlier runs did not run, so they are no longer in the tree: %s\n", plural(n, "subtest"), strings.Join(v.Gone[:min(n, 5)], ", "))
	}
	if p.Selection != nil {
		fmt.Fprintln(&b, p.Selection.Line())
	}
	fmt.Fprintln(&b, verdictWord(p, v))
	return b.String()
}

func estimate(p ci.Plan, i int) int64 {
	if i < 0 || i >= len(p.Shards) {
		return 0
	}
	return p.Shards[i].EstimateMS
}

func estimateLabel(ms int64) string {
	if ms == 0 {
		return "n/a"
	}
	return (time.Duration(ms) * time.Millisecond).String()
}

func shardState(p ci.Plan, v ci.Verdict, shard int, failed, flaky string) string {
	state := "pass"
	switch {
	case slices.Contains(v.Failed, shard):
		state = failed
	case slices.Contains(v.Flaky, shard):
		state = flaky
	}
	if shard >= 0 && shard < len(p.Shards) && len(p.Shards[shard].Units) == 0 {
		if state == "pass" {
			return "empty on purpose"
		}
		return state + "; empty on purpose"
	}
	return state
}

func checkMarkdown(p ci.Plan, shards []shardFiles, v ci.Verdict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## vtc check: %s\n\n", p.Task)
	fmt.Fprintf(&b, "**%s**\n\n", verdictWord(p, v))
	fmt.Fprintf(&b, "%s\n\n", p.Summary())
	if p.Selection != nil {
		fmt.Fprintf(&b, "%s\n\n", p.Selection.Line())
	}
	b.WriteString("| Shard | Verdict | Estimate | Wall |\n|---|---|---|---|\n")
	recorded := map[int]bool{}
	for _, s := range shards {
		recorded[s.rec.Shard] = true
		state := shardState(p, v, s.rec.Shard, "fail", "pass by --flaky-pass")
		fmt.Fprintf(&b, "| %d | %s | %s | %s |\n", s.rec.Shard, state, estimateLabel(estimate(p, s.rec.Shard)), textDuration(s.rec.WallMS))
	}
	for _, sh := range p.Shards {
		if len(sh.Units) > 0 || recorded[sh.Index] {
			continue
		}
		fmt.Fprintf(&b, "| %d | empty on purpose | %s | n/a |\n", sh.Index, estimateLabel(sh.EstimateMS))
	}
	if len(v.Problems) > 0 {
		b.WriteString("\nProblems:\n\n")
		for _, pr := range v.Problems {
			fmt.Fprintf(&b, "- %s\n", pr)
		}
	}
	return b.String()
}

const shardPackageFactor = 2

func (t ciTarget) beside() bool {
	return t.wrapper == nil && !t.modular() && len(t.routing.Rules) == 0 && !t.packageLimit && !goflagsSetP(t.identity.GOFLAGS)
}

func (t ciTarget) host(lanes int, use *shardUse) ci.Host {
	if lanes != 1 || !t.beside() {
		return ci.Host{}
	}
	user, system, _ := use.totals()
	procs := runtime.GOMAXPROCS(0)
	return ci.Host{Cores: procs, SideBySide: shardPackageFactor * procs, CPU: time.Duration(user+system) * time.Millisecond}
}

func (t ciTarget) tracks(lane ci.Lane, alone bool) [][]ci.Invocation {
	if !alone || !t.beside() {
		return [][]ci.Invocation{lane.Invocations}
	}
	var out [][]ci.Invocation
	at := map[string]int{}
	for _, inv := range lane.Invocations {
		key := ""
		if inv.Run != "" {
			key = inv.Packages[0]
		}
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], inv)
	}
	return out
}

func launchOrder(tracks [][]ci.Invocation) []int {
	var cut, whole []int
	for i, track := range tracks {
		if len(track) > 0 && track[0].Run != "" {
			cut = append(cut, i)
		} else {
			whole = append(whole, i)
		}
	}
	return append(cut, whole...)
}

func markBuilt(command, mark string) (string, bool) {
	engine := ci.Quote(self()) + " go-test " + gotestsplit.EngineWord + " "
	rest, ok := strings.CutPrefix(command, engine)
	return engine + ci.Quote(gotestsplit.BuiltWord+mark) + " " + rest, ok
}

const builtPoll = 5 * time.Millisecond

func awaitBuilt(mark string, over <-chan struct{}) {
	tick := time.NewTicker(builtPoll)
	defer tick.Stop()
	defer func() { _ = os.Remove(mark) }()
	for {
		if _, err := os.Stat(mark); err == nil {
			return
		}
		select {
		case <-over:
			return
		case <-tick.C:
		}
	}
}

func goflagsSetP(goflags string) bool {
	for _, w := range strings.Fields(goflags) {
		if name, _, _ := strings.Cut(strings.TrimLeft(w, "-"), "="); strings.HasPrefix(w, "-") && name == "p" {
			return true
		}
	}
	return false
}

func oversubscribe(lanes []ci.Lane, workers, procs int, goflags string) {
	if workers != 1 || len(lanes) != 1 || len(lanes[0].Invocations) == 0 || goflagsSetP(goflags) {
		return
	}
	if inv := &lanes[0].Invocations[0]; inv.Run == "" && inv.P == 0 {
		inv.P = shardPackageFactor * procs
	}
}

func pinnedToEngine(s port.Step) bool {
	return s.Split != nil && slices.Equal(s.Split.Options["engine"], []string{"vxtest"})
}

func pinnedToGo(s port.Step) bool {
	return s.Split != nil && slices.Equal(s.Split.Options["engine"], []string{"go"})
}
