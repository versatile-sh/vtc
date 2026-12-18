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
	example string
	options []option
}

var errHelp = errors.New("help printed")

var cwdOption = option{[]string{"cwd"}, "<dir>", "run as if started in <dir>: the configuration, .vtc/ and relative --filter patterns are read from there"}

var gateOption = option{[]string{"gate"}, "<name>", "the gate of vtc.yml to use: default the only one, or the one named check"}

var runCommand = command{
	name:    "run",
	example: "vtc run --affected",
	args:    "[step...]",
	summary: "Run the gate: every step, split and balanced across the machine.",
	about: "A step is one entry of the configuration; a split step's shards belong to it. A run is kept under\n" +
		".vtc/runs/<name>/ with report.json and one log per step. Output of the steps is never streamed:\n" +
		"the live lines say when each starts and ends, and `vtc report` shows the logs of failures.",
	options: []option{
		filterOption, affectedOption, baseOption, sinceOption, forceSelectionOption, allOption, forceOption, concurrencyOption, overlapOption, debugOption,
		{[]string{"cpus"}, "<n>", "CPU budget in cores, 0 for none (default the machine's CPUs or its cgroup quota, or budget.cpus in vtc.yml): a step starts when the cores it used in its last five passed runs fit what the running ones leave; a step with no record counts as 1 core; a step whose estimate is above the budget (an unknown one with --cpus below 1 included) runs alone"},
		{[]string{"mem"}, "<size>", "memory budget such as 512M or 2G, 0 for none (default the memory available when the run starts, or budget.mem in vtc.yml): a step starts when its recorded peak memory fits what the running ones leave; a step with no record counts as no memory"},
		serialOption,
		{[]string{"failure-first"}, "[=false]", "start the ready steps and shards that failed in the recent run records first (default true, or failure-first: false in vtc.yml): only the order changes, never what runs, and --serial keeps plan order"},
		gateOption,
		{[]string{"label"}, "<text>", "text added to the run folder name"},
		{[]string{"allow-dirty"}, "", "run isolate: worktree steps on HEAD even when the tree has uncommitted changes"},
		{[]string{"keep-tmp"}, "", "keep the TMPDIR of every step after it ends"},
		{[]string{"json"}, "", "print the report as JSON at the end; live lines go to stderr"},
		{[]string{"executor"}, "<name>", "where steps run (default local)"},
		{[]string{"ui"}, "<auto|tui|stream>", "what the run shows: tui, an interactive view of the shards, their test counts, the failures and their live logs, or stream, the start and\nend lines; auto (default) is tui when stdin and stdout are terminals and CI is not set, otherwise stream;\n--ui=tui where it cannot run falls back to stream with one warning; --json always streams"},
		cwdOption,
	},
}

var planCommand = command{
	name:    "plan",
	example: "vtc plan --affected",
	summary: "Print the plan of a run: waves, shards, estimates and the selection.",
	options: []option{
		filterOption, affectedOption, baseOption, sinceOption, forceSelectionOption, allOption, forceOption, concurrencyOption, overlapOption, debugOption, serialOption,
		{[]string{"units"}, "", "list every package and test of each shard instead of the first three"},
		gateOption,
		{[]string{"json"}, "", "print the plan as JSON, with the units of every shard"},
		cwdOption,
	},
}

var (
	filterOption         = option{[]string{"filter"}, "<pattern>", "Go package pattern (repeatable): narrows each step split or selected by gotest to the packages its\npackages and the pattern share; a step without packages is not narrowed; ./x is\nrelative to the project root; a narrowed split is still checked for completeness"}
	affectedOption       = option{[]string{"affected"}, "", "run only what the change since --base reaches: steps by inputs and selectors, packages of a split;\na step narrows only once its shadow streak reaches trust (see vtc shadow)"}
	baseOption           = option{[]string{"base"}, "<rev>", "the revision whose merge base with HEAD the change is measured from (default: the default branch)"}
	sinceOption          = option{[]string{"since"}, "<rev>", "same as --affected --base <rev>"}
	forceSelectionOption = option{[]string{"force-selection"}, "", "with --affected: narrow every step the selection narrows, whatever its trust"}
	concurrencyOption    = option{[]string{"concurrency", "jobs"}, "<n|N%>", "steps and shards running at once (default half the CPUs); 1 runs one at a time, still split"}
	debugOption          = option{[]string{"debug"}, "", "link the test binaries of the vxtest engine with debug information, as debug: true in the split options of every gotest step or VTC_DEBUG=1 do; they are built without it by default"}
	overlapOption        = option{[]string{"overlap"}, "", "let Go packages whose recorded run mostly waited run beside the -p ones, as overlap: true in the split options\nof every gotest step; one that fails there runs again without them and, when it passes, is reported as flaky"}
	allOption            = option{[]string{"all"}, "", "run every package of every go test step; without it, a trusted go test step (select and split by gotest)\nruns only the packages that changed since its last pass on this machine; affected: false in the file does the same"}
	forceOption          = option{[]string{"force"}, "", "run every package of every go test step, as --all"}
	serialOption         = option{[]string{"serial"}, "", "the reference run: one step at a time in file order, split steps unsplit"}
)

var commands = []command{
	{name: "init", summary: "Write the configuration, from mise or a commented starter.", example: "vtc init --from mise:check", options: []option{
		{[]string{"from"}, "<source:arg>", "read the steps from mise, for example mise:check"},
		{[]string{"expand"}, "<task,task|all>", "nested tasks whose commands each become a step, chained in file order"},
		{[]string{"independent"}, "<task,task|all>", "expanded tasks whose commands do not depend on each other"},
		{[]string{"force"}, "", "overwrite vtc.yml"},
		cwdOption,
	}},
	runCommand,
	profileCommand,
	{name: "ls", summary: "List the steps: their needs, how they split and select, and their command.", example: "vtc ls --packages", options: []option{
		{[]string{"packages"}, "", "also list the Go packages each step covers"},
		gateOption,
		{[]string{"json"}, "", "print JSON"},
		cwdOption,
	}},
	{name: "verify", summary: "Check, without running a task, that every split step runs each unit exactly once.", example: "vtc verify", options: []option{
		{[]string{"concurrency", "jobs"}, "<n|N%>", "shard count used when no time is recorded"},
		{[]string{"prove"}, "<task>", "prove the split of a wrapper command against its unsplit run: not implemented yet, refused"},
		{[]string{"json"}, "", "print the verdict of each split step as JSON"},
		gateOption, cwdOption,
	}},
	{name: "report", args: "[run]", summary: "Print the last run, or the run named.", example: "vtc report --json", options: []option{
		{[]string{"json"}, "", "print JSON"},
		{[]string{"html"}, "", "write report.html, one self-contained offline page of the run history (trends, slowest tests, flaky tests,\nregressions, shard balance, cache, findings), and summary.md, the top findings for a CI step summary"},
		{[]string{"out"}, "<dir>", "with --html: the folder to write to (default .vtc/report)"},
		{[]string{"runs"}, "<n>", "with --html: how many recent runs of the gate to show (default 20)"},
		cwdOption,
	}},
	{name: "compare", args: "[runA [runB]]", summary: "SAME or DIFF per task between two runs of one tree; exit 1 on any DIFF.", example: "vtc compare",
		about: "With no run named, compares the newest serial run with the newest full parallel run; with one,\ncompares it with the newest other run.",
		options: []option{
			{[]string{"allow-different-tree"}, "", "compare runs of different heads or trees, saying so in the output"},
			{[]string{"json"}, "", "print JSON"}, cwdOption,
		}},
	{name: "shadow", args: "[status]", summary: "Run the selection and the full check on one tree, compare them and append the verdict to the ledger.", example: "vtc shadow status",
		about: "vtc shadow status prints, per task, the agreements in a row, misses, flakes and the time saved.",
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
	ciPlanCommand, testCommand, timesCommand, checkCommand, depsCommand,
	configCommand, inputsCommand, historyCommand, runsCommand, flakyCommand, insightCommand, uiCommand, explainCommand, schemaCommand, doctorCommand, cacheCommand, cleanCommand, versionCommand,
	{name: "go-test", args: "<go test flags> <package...>", summary: "Run go test -json -count=1, reusing the test binaries of unchanged packages.", example: "vtc go-test ./app/...",
		about: "The shards of a split step with binaries: reuse run through it. Each package's test binary is kept under the user\ncache and linked again only when its build changes; words it cannot pass to a test binary run through go test itself.\nWith -engine=vxtest first (a vxtest binary on PATH, or engine: vxtest) the words run through vxtest, falling back to go test."},
	playwrightCommand,
	jestCommand,
	vitestCommand,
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
	fmt.Fprintf(&b, "usage: vtc %s", c.name)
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
	if c.example != "" {
		fmt.Fprintf(&b, "\nexample:\n  $ %s\n", c.example)
	}
	if len(c.options) == 0 {
		return b.String()
	}
	labels := make([]string, len(c.options))
	width := 0
	for i, o := range c.options {
		names := make([]string, len(o.names))
		for j, n := range o.names {
			names[j] = dashes(n) + n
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

func dashes(name string) string {
	if len(name) == 1 {
		return "-"
	}
	return "--"
}

func usageText() string {
	var b strings.Builder
	b.WriteString("vtc orchestrates the tests of a project: it splits them into time-balanced shards, runs them in parallel,\nrecords every step and proves that a faster run is the same check as the serial one.\n\nusage: vtc <command> [flags]\n\ncommands:\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "  %-8s %s\n", c.name, c.summary)
	}
	b.WriteString("\nvtc help <command> prints the flags and an example of a command; vtc --version prints the version.\n")
	b.WriteString("vtc --trace <file> <command>, or VTC_TRACE=<file>, writes a trace of phases, child processes and state files (see the README).\n\n")
	b.WriteString("exit status: 0 passed, nothing affected, SAME, verified or the selection agreed; 1 a step failed, DIFF,\na split drops or doubles work, or the selection missed, differed or is unproven; 2 usage or configuration error")
	return b.String()
}

func flagSet(c command) *flag.FlagSet {
	fs := flag.NewFlagSet("vtc "+c.name, flag.ContinueOnError)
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
		return nil, codedUsage(codeBadFlag, fmt.Sprintf("%v (see vtc %s --help)", err, c.name))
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
