package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/versatile-sh/shinsoku/insight"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

const (
	profileVar      = "VTC_PROFILE"
	hintsVar        = "VTC_HINTS"
	profileJSON     = "report.json"
	profileMarkdown = "report.md"
	defaultRuns     = 20
	shownFindings   = 3
)

var profileOwn = []option{
	{[]string{"top"}, "<n>", "how many packages, tests, flaky tests and regressions to list (default " + strconv.Itoa(insight.DefaultTop) + ")"},
	{[]string{"runs"}, "<n>", "how many earlier runs of the gate form the history (default " + strconv.Itoa(defaultRuns) + ")"},
	{[]string{"out"}, "<dir>", "where to write report.json and report.md (default .shinsoku/profile/<run>)"},
	{[]string{"rerun"}, "<n>", "rerun the n slowest Go packages once each with CPU and memory profiles, 0 for none (default " + strconv.Itoa(defaultRerun) + ")"},
	{[]string{"last"}, "", "profile the last finished run instead of running the gate"},
	{[]string{"prompt"}, "", "print a compact brief for an AI agent on stdout (the top findings and the paths of the report and profiles); the run lines go to stderr"},
	cwdOption,
}

var profileCommand = command{
	name:    "profile",
	args:    "[step...]",
	example: "shinsoku profile --top 5",
	summary: "Run the gate and write where its time goes and what to fix first, for an agent or a person.",
	about: "Writes report.json (schema " + strconv.Itoa(insight.Schema) + ") and report.md in one folder: wall, CPU and memory per step, the slowest\n" +
		"packages and tests with their share, shard balance, the test cache, flaky tests, tests slower than their history,\n" +
		"and findings with their evidence and class of fix. The run flags are those of shinsoku run. VTC_PROFILE=<dir>\n" +
		"writes the same report after any run; a run of at least 10s prints one hint line on stderr when it sees a\n" +
		"bottleneck, unless VTC_HINTS=0.",
	options: append(slices.Clone(profileOwn), runCommand.options[:len(runCommand.options)-1]...),
}

type profileOptions struct {
	top, runs int
	rerun     int
	out       string
	last      bool
	prompt    bool
	cwd       string
}

func profileCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	o, rest, err := parseProfile(args)
	if err != nil {
		return err
	}
	if env, err = env.at(o.cwd); err != nil {
		return err
	}
	var ran error
	if o.last {
		if len(rest) > 0 {
			return badUsage("profile --last takes no run flags or steps (see shinsoku help profile)")
		}
	} else {
		env.Hints, env.Profile = false, ""
		runOut := stdout
		if o.prompt {
			runOut = stderr
		}
		ran = runOrPlan(ctx, env, runCommand, rest, runOut, stderr)
		if ran != nil && !errors.Is(ran, errFailed) {
			return ran
		}
	}
	dir, r, err := writeProfile(ctx, env, o.out, o.top, o.runs, o.rerun)
	if err != nil {
		return err
	}
	if o.prompt {
		if err := insight.WritePrompt(stdout, r, filepath.ToSlash(dir), profileFiles(env, dir)); err != nil {
			return err
		}
		return ran
	}
	lines := stdout
	if wantsJSON(rest) {
		lines = stderr
	}
	fmt.Fprintf(lines, "profile  %s\n", filepath.ToSlash(filepath.Join(dir, profileMarkdown)))
	for _, f := range r.Findings[:min(shownFindings, len(r.Findings))] {
		fmt.Fprintf(lines, "finding  %s: %s\n", f.Kind, f.Detail)
	}
	return ran
}

func parseProfile(args []string) (profileOptions, []string, error) {
	o := profileOptions{top: insight.DefaultTop, runs: defaultRuns, rerun: defaultRerun}
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			rest = append(rest, a)
			continue
		}
		switch name {
		case "help", "h":
			return o, nil, helpError{profileCommand}
		case "last":
			o.last = !hasValue || value == "true"
			continue
		case "prompt":
			o.prompt = !hasValue || value == "true"
			continue
		case "top", "runs", "rerun", "out", "cwd":
		default:
			rest = append(rest, a)
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return o, nil, badUsage(fmt.Sprintf("--%s needs a value (see shinsoku help profile)", name))
			}
			i++
			value = args[i]
		}
		switch name {
		case "out":
			o.out = value
		case "cwd":
			o.cwd = value
		default:
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || (n == 0 && name != "rerun") {
				return o, nil, badUsage(fmt.Sprintf("--%s %q: give a whole number of at least 1 (0 too for --rerun)", name, value))
			}
			switch name {
			case "top":
				o.top = n
			case "runs":
				o.runs = n
			default:
				o.rerun = n
			}
		}
	}
	return o, rest, nil
}

func profileFiles(env Env, dir string) []string {
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Dir, dir)
	}
	var out []string
	for _, pattern := range []string{"*.pprof", "*.top.txt"} {
		found, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, f := range found {
			out = append(out, filepath.Base(f))
		}
	}
	slices.Sort(out)
	return out
}

func writeProfile(ctx context.Context, env Env, out string, top, runs, rerun int) (string, insight.Report, error) {
	recent, err := env.store().Recent(runs+1, func(r schema.Report) bool { return r.Status != "" })
	if err != nil {
		return "", insight.Report{}, err
	}
	if len(recent) == 0 {
		return "", insight.Report{}, errors.New("no finished run to profile (fix: shinsoku profile, or shinsoku run first)")
	}
	cur := recent[len(recent)-1]
	var past []insight.Run
	for _, r := range recent[:len(recent)-1] {
		if r.Gate == cur.Gate {
			past = append(past, env.loadRun(r))
		}
	}
	found, err := env.flakyTests()
	if err != nil {
		return "", insight.Report{}, err
	}
	flaky := make([]insight.Flaky, len(found))
	for i, f := range found {
		flaky[i] = insight.Flaky{Name: f.Name, Failed: f.Failed, Runs: f.Runs, Source: f.Source}
	}
	r := insight.Analyze(env.loadRun(cur), past, flaky, insight.Options{Top: top})
	if out == "" {
		out = filepath.Join(env.Dir, ".shinsoku", "profile", cur.Name)
	} else if !filepath.IsAbs(out) {
		out = filepath.Join(env.Dir, out)
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return "", insight.Report{}, err
	}
	collectProfiles(ctx, env, cur, &r, out, rerun)
	var js bytes.Buffer
	if err := printJSON(&js, r); err != nil {
		return "", insight.Report{}, err
	}
	var md bytes.Buffer
	if err := insight.WriteMarkdown(&md, r); err != nil {
		return "", insight.Report{}, err
	}
	for name, data := range map[string][]byte{profileJSON: js.Bytes(), profileMarkdown: md.Bytes()} {
		if err := os.WriteFile(filepath.Join(out, name), data, 0o600); err != nil {
			return "", insight.Report{}, err
		}
	}
	shown := out
	if rel, err := filepath.Rel(env.Dir, out); err == nil && !strings.HasPrefix(rel, "..") {
		shown = rel
	}
	return shown, r, nil
}

func (env Env) loadRun(r schema.Report) insight.Run {
	p := pastRun{report: r, dir: port.RunDir{Name: r.Name, Path: filepath.Join(env.store().Root, r.Name)}}
	run := insight.Run{Report: r, Results: map[string]port.ShardResults{}}
	for _, s := range r.Steps {
		if got, ok := p.results(env, s); ok {
			run.Results[s.ID] = got
		}
	}
	return run
}

type runResults struct {
	mu   sync.Mutex
	byID map[string]port.ShardResults
}

func watchResults(env Env) *runResults {
	if !env.Hints || env.Profile != "" {
		return nil
	}
	return &runResults{byID: map[string]port.ShardResults{}}
}

func (s *runResults) add(id string, got port.ShardResults) {
	s.mu.Lock()
	s.byID[id] = got
	s.mu.Unlock()
}

func afterRun(ctx context.Context, env Env, report schema.Report, seen *runResults, stderr io.Writer) {
	if env.Profile != "" {
		out, _, err := writeProfile(ctx, env, env.Profile, insight.DefaultTop, defaultRuns, defaultRerun)
		if err != nil {
			fmt.Fprintf(stderr, "shinsoku: %s: %v\n", profileVar, err)
			return
		}
		fmt.Fprintf(stderr, "profile  %s\n", filepath.ToSlash(filepath.Join(out, profileMarkdown)))
		return
	}
	if seen == nil || report.WallMS < insight.HintFloorMS {
		return
	}
	seen.mu.Lock()
	run := insight.Run{Report: report, Results: seen.byID}
	r := insight.Analyze(run, nil, nil, insight.Options{Top: 1})
	seen.mu.Unlock()
	if line, ok := insight.Hint(r); ok {
		fmt.Fprintln(stderr, line)
	}
}

func takeEnv(environ []string, key string) (string, []string) {
	value, found := lookupEnv(environ, key)
	if !found {
		return "", environ
	}
	return value, slices.DeleteFunc(slices.Clone(environ), func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
}
