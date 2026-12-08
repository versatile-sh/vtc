package app

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/ci"
)

const defaultHistory = 10

var historyCommand = command{
	name:    "history",
	summary: "List past runs and CI shards: when, commit, mode, wall, CPU, memory, verdict and tests.",
	about: "Reads .shinsoku/runs/ and the shard records under " + defaultShardDir + "; newest first. CPU is the sum over steps, memory the\n" +
		"largest peak of any step. TESTS and FAILED TESTS count the tests the split steps recorded; a run without split results shows -.\n" +
		"A package that failed with no failing test shows only in the verdict.",
	example: "shinsoku history -n 5",
	options: []option{
		{[]string{"n"}, "<count>", "how many entries to show (default " + strconv.Itoa(defaultHistory) + ")"},
		jsonOption, cwdOption,
	},
}

type historyEntry struct {
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Start      time.Time `json:"start"`
	Ref        string    `json:"ref,omitempty"`
	Dirty      bool      `json:"dirty,omitempty"`
	Mode       string    `json:"mode"`
	Shards     int       `json:"shards"`
	WallMS     int64     `json:"wall_ms"`
	CPUMS      int64     `json:"cpu_ms"`
	PeakRSSKiB int64     `json:"peak_rss_kib"`
	Verdict    string    `json:"verdict"`
	Tests      int       `json:"tests"`
	Failed     int       `json:"failed"`
}

func historyCmd(env Env, args []string, stdout io.Writer) error {
	c := historyCommand
	fs := flagSet(c)
	count := fs.Int("n", defaultHistory, "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("history takes no arguments (see shinsoku help history)")
	}
	if *count < 1 {
		return badUsage("-n must be at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	entries, err := env.history(*count)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(stdout, map[string]any{"history": entries})
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "no runs recorded (fix: shinsoku run)")
		return nil
	}
	renderHistory(stdout, term.PaletteFor(stdout, env.Environ), env.Now(), entries)
	return nil
}

func (env Env) history(n int) ([]historyEntry, error) {
	runs, err := env.pastRuns()
	if err != nil {
		return nil, err
	}
	type item struct {
		entry historyEntry
		run   int
	}
	items := make([]item, 0, len(runs))
	for i, run := range runs {
		items = append(items, item{entry: runEntry(run), run: i})
	}
	for _, e := range env.shardEntries() {
		items = append(items, item{entry: e, run: -1})
	}
	slices.SortStableFunc(items, func(a, b item) int { return b.entry.Start.Compare(a.entry.Start) })
	items = items[:min(len(items), n)]
	out := make([]historyEntry, len(items))
	for i, it := range items {
		out[i] = it.entry
		if it.run >= 0 {
			env.countTests(&out[i], runs[it.run])
		}
	}
	return out, nil
}

func runEntry(run pastRun) historyEntry {
	r := run.report
	e := historyEntry{Kind: "run", Name: r.Name, Start: r.Start, Mode: string(r.Mode), WallMS: r.WallMS, Verdict: string(r.Status), Tests: -1, Failed: -1}
	if e.Verdict == "" {
		e.Verdict = "unfinished"
	}
	if r.Git != nil {
		e.Ref, e.Dirty = r.Git.Head, r.Git.Dirty
	}
	for _, s := range r.Steps {
		e.CPUMS += s.UserCPUMS + s.SystemCPUMS
		e.PeakRSSKiB = max(e.PeakRSSKiB, s.PeakRSSKiB)
		if s.SplitOf != "" {
			e.Shards++
		}
	}
	return e
}

func (env Env) countTests(e *historyEntry, run pastRun) {
	for _, s := range run.report.Steps {
		if got, ok := run.results(env, s); ok {
			e.Tests, e.Failed = max(e.Tests, 0)+len(got.Tests), max(e.Failed, 0)+failedCount(got.Tests)
		}
	}
}

func (env Env) shardEntries() []historyEntry {
	paths, _ := filepath.Glob(filepath.Join(env.Dir, defaultShardDir, "*", ci.RecordFile))
	plan, planID, havePlan := env.defaultPlan()
	var out []historyEntry
	for _, path := range paths {
		data, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			continue
		}
		rec, err := ci.ParseRecord(data)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		e := historyEntry{
			Kind: "shard", Name: rec.Task + " " + filepath.Base(filepath.Dir(path)), Start: info.ModTime().UTC(), Ref: shortRef(rec.Identity.Commit),
			Mode: fmt.Sprintf("shard %d/%d", rec.Shard+1, rec.Of), Shards: 1, WallMS: rec.WallMS, Verdict: shardVerdict(rec, plan, planID, havePlan),
		}
		for _, tests := range rec.Tests {
			e.Tests += len(tests)
			for _, t := range tests {
				if t.Result == "fail" {
					e.Failed++
				}
			}
		}
		out = append(out, e)
	}
	return out
}

func (env Env) defaultPlan() (ci.Plan, string, bool) {
	data, err := os.ReadFile(filepath.Join(env.Dir, defaultPlanFile))
	if err != nil {
		return ci.Plan{}, "", false
	}
	plan, err := ci.ParsePlan(data)
	if err != nil {
		return ci.Plan{}, "", false
	}
	return plan, ci.ID(data), true
}

func shardVerdict(rec ci.Record, plan ci.Plan, planID string, havePlan bool) string {
	switch {
	case rec.Passed:
		return string(schema.StatusPassed)
	case !rec.FlakyPass:
		return string(schema.StatusFailed)
	case !havePlan || rec.Plan != planID:
		return "flaky-pass unchecked"
	}
	if ok, _ := ci.Accepted(plan, rec); ok {
		return "passed by flaky-pass"
	}
	return string(schema.StatusFailed)
}

func shortRef(commit string) string {
	return commit[:min(len(commit), 7)]
}

func failedCount(tests []port.TestResult) int {
	n := 0
	for _, t := range tests {
		if t.Result == "fail" {
			n++
		}
	}
	return n
}

func renderHistory(w io.Writer, p term.Palette, now time.Time, entries []historyEntry) {
	cols := []term.Col{{Head: "WHEN"}, {Head: "REF"}, {Head: "MODE"}, {Head: "SHARDS", Right: true}, {Head: "WALL", Right: true}, {Head: "CPU", Right: true}, {Head: "MAX RSS", Right: true}, {Head: "VERDICT"}, {Head: "TESTS", Right: true}, {Head: "FAILED TESTS", Right: true}}
	rows := make([][]string, len(entries))
	for i, e := range entries {
		ref := e.Ref
		if e.Dirty {
			ref += "+"
		}
		rows[i] = []string{term.Ago(now, e.Start), cmp.Or(ref, "-"), e.Mode, countCell(e.Shards, 1), term.Dur(e.WallMS), cpuCell(e.CPUMS), term.MB(e.PeakRSSKiB), e.Verdict, countCell(e.Tests, 0), countCell(e.Failed, 0)}
	}
	term.Table(w, p, cols, rows, func(row, col int, cell string) string {
		if col == 7 {
			return strings.Replace(cell, entries[row].Verdict, verdictPaint(p, entries[row].Verdict), 1)
		}
		return cell
	})
}

func cpuCell(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return term.Dur(ms)
}

func countCell(n, least int) string {
	if n < least {
		return "-"
	}
	return strconv.Itoa(n)
}
