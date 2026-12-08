package app

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type option struct {
	names []string
	arg   string
	help  string
}

type command struct {
	name    string
	args    string
	summary string
	about   string
	options []option
}

var errHelp = errors.New("help printed")

var cwdOption = option{[]string{"cwd"}, "<dir>", "run as if started in <dir>: the configuration, .shinsoku/ and relative --filter patterns are read from there"}

var gateOption = option{[]string{"gate"}, "<name>", "the gate of shinsoku.yml to use: default the only one, or the one named check"}

var runCommand = command{
	name: "run", args: "[task...]",
	summary: "Run the check: every task, or the tasks named and the tasks they depend on.",
	about: "A task is a step id of the configuration; a split step's shards belong to it. A run is kept under\n" +
		".shinsoku/runs/<name>/ with report.json and one log per step. Output of the steps is never streamed:\n" +
		"the live lines say when each starts and ends, and `shinsoku report` shows the logs of failures.",
	options: []option{
		{[]string{"filter"}, "<pattern>", "Go package pattern (repeatable): narrows each task split or selected by gotest to the packages its\npackages and the pattern share; a task without packages runs only when named or needed; ./x is\nrelative to the project root; a narrowed split is still checked for completeness"},
		{[]string{"affected"}, "", "run only what the change since --base reaches: tasks by inputs and selectors, packages of a split;\na task narrows only once its shadow streak reaches trust (see shinsoku shadow)"},
		{[]string{"base"}, "<rev>", "the revision whose merge base with HEAD the change is measured from (default: the default branch)"},
		{[]string{"since"}, "<rev>", "same as --affected --base <rev>"},
		{[]string{"all"}, "", "run every package of every go test task; without it, a trusted go test task (select and split by gotest)\nruns only the packages that changed since its last pass on this machine; affected: false in the file does the same"},
		{[]string{"dry", "dry-run"}, "[=json]", "print the plan (waves, shards, estimates, the selection) instead of running it"},
		{[]string{"graph"}, "[=file]", "print the task graph of the selected tasks instead of running: DOT on stdout, or written to file\nending in .dot, .mmd or .json"},
		{[]string{"force"}, "", "read no cached result: every task runs, every package of it as with --all; passing results are still stored"},
		{[]string{"no-cache"}, "", "neither read nor store cached results"},
		{[]string{"force-selection"}, "", "with --affected: narrow every task the selection narrows, whatever its trust"},
		{[]string{"concurrency", "jobs"}, "<n|N%>", "tasks and shards running at once (default half the CPUs); 1 runs one at a time, still split"},
		{[]string{"cpus"}, "<n>", "CPU budget in cores (default 0, none): a task starts when the cores it used in its last five passed runs fit what the running ones leave; a task with no record counts as 1 core; a task whose estimate is above the budget (an unknown one with --cpus below 1 included) runs alone"},
		{[]string{"mem"}, "<size>", "memory budget such as 512M or 2G (default none): a task starts when its recorded peak memory fits what the running ones leave; a task with no record counts as no memory"},
		{[]string{"serial"}, "", "the reference run: one task at a time in file order, split steps unsplit"},
		{[]string{"continue"}, "[=false]", "keep going after a failure, skipping only the tasks that need it (default true);\n--continue=false stops everything at the first failure"},
		{[]string{"fail-fast"}, "", "same as --continue=false"},
		{[]string{"only"}, "", "run only the tasks named, not the tasks they depend on"},
		{[]string{"output-logs"}, "<mode>", "live lines: full (start and end of every task), errors-only (tasks that did not pass), none"},
		{[]string{"ui"}, "<tui|stream>", "what the run shows: tui, an interactive view of the tasks and their logs (default on a terminal), or stream, the start and\nend lines (default when stdout is not a terminal or CI is set); tui on a non-terminal falls back to stream with one warning;\nshinsoku.yml and shinsoku.json may set it as ui"},
		{[]string{"summarize"}, "", "print the path of the run summary, report.json, which every run writes"},
		gateOption,
		{[]string{"label"}, "<text>", "text added to the run folder name"},
		{[]string{"allow-dirty"}, "", "run isolate: worktree tasks on HEAD even when the tree has uncommitted changes"},
		{[]string{"keep-tmp"}, "", "keep the TMPDIR of every task after it ends"},
		{[]string{"json"}, "", "print the report as JSON at the end; live lines go to stderr"},
		{[]string{"executor"}, "<name>", "where tasks run (default local)"},
		cwdOption,
	},
}

var commands = []command{
	{name: "init", summary: "Write the configuration, from a task runner or a commented starter.", options: []option{
		{[]string{"from"}, "<source:arg>", "read the steps from a task runner, for example mise:check"},
		{[]string{"format"}, "<yml|json>", "shinsoku.yml or shinsoku.json (default yml, or json when shinsoku.json or turbo.json exists)"},
		{[]string{"expand"}, "<task,task|all>", "nested tasks whose commands each become a step, chained in file order"},
		{[]string{"independent"}, "<task,task|all>", "expanded tasks whose commands do not depend on each other"},
		{[]string{"force"}, "", "overwrite the configuration file of the same format"},
		cwdOption,
	}},
	runCommand,
	{name: "ls", summary: "List the tasks: their needs, how they split and select, and their command.", options: []option{
		{[]string{"packages"}, "", "also list the Go packages each task covers"},
		gateOption,
		{[]string{"json"}, "", "print JSON"},
		cwdOption,
	}},
	{name: "verify", summary: "Check, without running a task, that every split step runs each unit exactly once.", options: []option{
		{[]string{"concurrency", "jobs"}, "<n|N%>", "shard count used when no time is recorded"},
		{[]string{"prove"}, "<task>", "prove the split of a wrapper command against its unsplit run: not implemented yet, refused"},
		gateOption, cwdOption,
	}},
	{name: "report", args: "[run]", summary: "Print the last run, or the run named.", options: []option{
		{[]string{"json"}, "", "print JSON"}, cwdOption,
	}},
	{name: "compare", args: "[runA [runB]]", summary: "SAME or DIFF per task between two runs of one tree; exit 1 on any DIFF.",
		about: "With no run named, compares the newest serial run with the newest full parallel run; with one,\ncompares it with the newest other run.",
		options: []option{
			{[]string{"allow-different-tree"}, "", "compare runs of different heads or trees, saying so in the output"},
			{[]string{"json"}, "", "print JSON"}, cwdOption,
		}},
	{name: "shadow", args: "[status]", summary: "Run the selection and the full check on one tree, compare them and append the verdict to the ledger.",
		about: "shinsoku shadow status prints, per task, the agreements in a row, misses, flakes and the time saved.",
		options: []option{
			{[]string{"base"}, "<rev>", "the revision whose merge base with HEAD the change is measured from (default: the default branch)"},
			{[]string{"since"}, "<rev>", "same as --base"},
			{[]string{"independent-full"}, "", "rerun every task in the full run instead of reusing identical ones"},
			{[]string{"confirm"}, "[=false]", "rerun a disagreement once on both sides (default true)"},
			{[]string{"concurrency", "jobs"}, "<n|N%>", "tasks and shards running at once"},
			{[]string{"executor"}, "<name>", "where tasks run (default local)"},
			gateOption,
			{[]string{"json"}, "", "status only: print JSON"},
			cwdOption,
		}},
	{name: "cache", args: "status|clear", summary: "Show what the result cache holds and how far each task is trusted, or delete entries.",
		about: "shinsoku cache status [--json] prints, per task, the entries, their size, the cache streak, hits used and checks;\nshinsoku cache clear [--task id] deletes entries. Each takes --gate and --cwd."},
	graphCommand,
	watchCommand,
	pruneCommand,
	{name: "plan", args: "[task...]", summary: "Same as shinsoku run --dry."},
	{name: "go-test", args: "<go test flags> <package...>", summary: "Run go test -json -count=1, reusing the test binaries of unchanged packages.",
		about: "The shards of a split step with binaries: reuse run through it. Each package's test binary is kept under the user\ncache and linked again only when its build changes; words it cannot pass to a test binary run through go test itself."},
	playwrightCommand,
}

func findCommand(name string) (command, bool) {
	for _, c := range commands {
		if c.name == name {
			return c, true
		}
	}
	return command{}, false
}

func (c command) help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "usage: shinsoku %s", c.name)
	if c.args != "" {
		fmt.Fprintf(&b, " %s", c.args)
	}
	if len(c.options) > 0 {
		b.WriteString(" [flags]")
	}
	fmt.Fprintf(&b, "\n\n%s\n", c.summary)
	if c.about != "" {
		fmt.Fprintf(&b, "\n%s\n", c.about)
	}
	if len(c.options) == 0 {
		return b.String()
	}
	labels := make([]string, len(c.options))
	width := 0
	for i, o := range c.options {
		names := make([]string, len(o.names))
		for j, n := range o.names {
			names[j] = "--" + n
		}
		labels[i] = strings.Join(names, ", ")
		if o.arg != "" {
			sep := " "
			if strings.HasPrefix(o.arg, "[") {
				sep = ""
			}
			labels[i] += sep + o.arg
		}
		width = max(width, len(labels[i]))
	}
	b.WriteString("\nflags:\n")
	for i, o := range c.options {
		lines := strings.Split(o.help, "\n")
		fmt.Fprintf(&b, "  %-*s  %s\n", width, labels[i], lines[0])
		for _, l := range lines[1:] {
			fmt.Fprintf(&b, "  %-*s  %s\n", width, "", l)
		}
	}
	return b.String()
}

func usageText() string {
	var b strings.Builder
	b.WriteString("shinsoku runs the check of a Go project as parallel tasks, records every task and proves that a faster\nrun is the same check as the serial one.\n\nusage: shinsoku <command> [flags]\n\ncommands:\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-8s %s\n", c.name, c.summary)
	}
	b.WriteString("\nshinsoku <command> --help prints the flags of a command; shinsoku --version prints the version.\n\n")
	b.WriteString("exit status: 0 passed, nothing affected, all cached, SAME, verified or the selection agreed; 1 a task failed, DIFF,\na split drops or doubles work, or the selection missed, differed or is unproven; 2 usage or configuration error")
	return b.String()
}

func flagSet(c command) *flag.FlagSet {
	fs := flag.NewFlagSet("shinsoku "+c.name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

func parseArgs(c command, fs *flag.FlagSet, args []string) ([]string, error) {
	positional, err := parseFlags(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return nil, helpError{c}
	case err != nil:
		return nil, badUsage(fmt.Sprintf("%v (see shinsoku %s --help)", err, c.name))
	}
	return positional, nil
}

type helpError struct{ c command }

func (h helpError) Error() string { return h.c.help() }

func (helpError) Is(target error) bool { return target == errHelp }

type stringsValue []string

func (s *stringsValue) String() string { return strings.Join(*s, ",") }

func (s *stringsValue) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type dryValue struct{ mode *string }

func (d dryValue) String() string {
	if d.mode == nil {
		return ""
	}
	return *d.mode
}

func (d dryValue) Set(v string) error {
	switch v {
	case "true", "text":
		*d.mode = "text"
	case "json":
		*d.mode = "json"
	case "false":
		*d.mode = ""
	default:
		return fmt.Errorf("--dry takes text or json, not %q", v)
	}
	return nil
}

func (dryValue) IsBoolFlag() bool { return true }

type continueValue struct{ failFast *bool }

func (c continueValue) String() string {
	if c.failFast != nil && *c.failFast {
		return "false"
	}
	return "true"
}

func (c continueValue) Set(v string) error {
	switch v {
	case "true", "dependencies-successful":
		*c.failFast = false
	case "false", "never":
		*c.failFast = true
	case "always":
		return errors.New("--continue=always would run a task after a task it needs failed, which shinsoku never does; --continue skips only those tasks")
	default:
		return fmt.Errorf("--continue takes true or false, not %q", v)
	}
	return nil
}

func (continueValue) IsBoolFlag() bool { return true }

type sinceValue struct {
	base     *string
	affected *bool
}

func (s sinceValue) String() string {
	if s.base == nil {
		return ""
	}
	return *s.base
}

func (s sinceValue) Set(v string) error {
	*s.base = v
	if s.affected != nil {
		*s.affected = true
	}
	return nil
}

func concurrency(text string, cpus int) (int, error) {
	if pct, ok := strings.CutSuffix(text, "%"); ok {
		n, err := strconv.ParseFloat(pct, 64)
		if err != nil || n <= 0 {
			return 0, badUsage(fmt.Sprintf("--concurrency %q: a percentage must be above 0, for example 50%%", text))
		}
		return max(1, int(float64(cpus)*n/100)), nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 1 {
		return 0, badUsage(fmt.Sprintf("--concurrency %q: give a whole number of at least 1, or a percentage of the CPUs such as 50%%", text))
	}
	return n, nil
}

func defaultConcurrency(cpus int) string {
	return strconv.Itoa(max(1, cpus/2))
}
