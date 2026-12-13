package app

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/report/term"
	"github.com/versatile-sh/vtc/internal/runrec"
)

const (
	defaultRunsList  = 10
	defaultRunsTrend = 20
	maxRunsRead      = 1000
)

var runsCommand = command{
	name: "runs", args: "[run | trends]", example: "shinsoku runs trends --runs 20 --top 5",
	summary: "List, inspect and trend the run records: slowest tests over the last runs and tests flaky on one commit.",
	about: "Reads the run records, .shinsoku/runs/<run>/run.json, that every run and test --shard writes. With no argument it lists\n" +
		"the newest records; with a run name it prints that record; trends lists the slowest tests over the last --runs records\n" +
		"(by their median) and the flaky ones: a test that failed and passed in records of the same tree hash (or, without one,\n" +
		"the same commit on a clean tree), the same OS and architecture and the same kind and mode of run, or that a shard\n" +
		"rerun labelled flaky or passes-alone. A test is its package and name. A record of a dirty tree with no tree hash never\n" +
		"counts for flakiness: a test fixed between two runs of an edited tree is not flaky. A record that cannot be read is\n" +
		"skipped with one warning. -n and --runs read at most 1000 records.",
	options: []option{
		{[]string{"n"}, "<count>", "list: how many records to show (default " + strconv.Itoa(defaultRunsList) + ", at most " + strconv.Itoa(maxRunsRead) + ")"},
		{[]string{"runs"}, "<n>", "trends: how many recent records to read (default " + strconv.Itoa(defaultRunsTrend) + ", at most " + strconv.Itoa(maxRunsRead) + ")"},
		{[]string{"top"}, "<n>", "trends: how many slowest tests to show (default " + strconv.Itoa(defaultTop) + ")"},
		jsonOption, cwdOption,
	},
}

type runsEntry struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Gate       string    `json:"gate,omitempty"`
	Task       string    `json:"task,omitempty"`
	Commit     string    `json:"commit"`
	Branch     string    `json:"branch,omitempty"`
	Dirty      bool      `json:"dirty"`
	Start      time.Time `json:"start"`
	Status     string    `json:"status"`
	WallMS     int64     `json:"wall_ms"`
	CPUMS      int64     `json:"cpu_ms"`
	PeakRSSKiB int64     `json:"peak_rss_kib"`
	Tests      int       `json:"tests"`
	Failed     int       `json:"failed"`
	Flaky      int       `json:"flaky"`
	HitRate    float64   `json:"cache_hit_rate"`
	SavedMS    int64     `json:"cache_saved_ms_est"`
}

type runsDoc struct {
	Schema string      `json:"schema"`
	Runs   []runsEntry `json:"runs"`
}

type trendTest struct {
	Name     string  `json:"name"`
	Package  string  `json:"package,omitempty"`
	Runs     int     `json:"runs"`
	LastMS   int64   `json:"last_ms"`
	MedianMS int64   `json:"median_ms"`
	MaxMS    int64   `json:"max_ms"`
	Series   []int64 `json:"series_ms"`
}

type trendFlaky struct {
	Name    string `json:"name"`
	Package string `json:"package,omitempty"`
	Failed  int    `json:"failed"`
	Passed  int    `json:"passed"`
	Commit  string `json:"commit"`
	Source  string `json:"source"`
}

type trendsDoc struct {
	Schema  string       `json:"schema"`
	Runs    int          `json:"runs"`
	Slowest []trendTest  `json:"slowest"`
	Flaky   []trendFlaky `json:"flaky"`
}

func runsCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c := runsCommand
	fs := flagSet(c)
	count := fs.Int("n", defaultRunsList, "")
	window := fs.Int("runs", defaultRunsTrend, "")
	top := fs.Int("top", defaultTop, "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	ref, err := oneOptional(positional, "run or trends")
	if err != nil {
		return err
	}
	if *count < 1 || *window < 1 || *top < 1 {
		return badUsage("-n, --runs and --top must be at least 1")
	}
	if *count > maxRunsRead || *window > maxRunsRead {
		return badUsage(fmt.Sprintf("-n and --runs read at most %d records", maxRunsRead))
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	root := env.store().Root
	switch ref {
	case "":
		return listRuns(env, root, *count, *asJSON, stdout, stderr)
	case "trends":
		return runTrends(env, root, *window, *top, *asJSON, stdout, stderr)
	}
	if !runrec.ValidName(ref) {
		return badUsage(fmt.Sprintf("%q is not a run name: name a run as shinsoku runs lists it, such as 20261208T101500Z-4f3a9c1-parallel", ref))
	}
	rec, err := runrec.Load(root, ref)
	if errors.Is(err, runrec.ErrNotFound) {
		return coded(codeNoRun, fmt.Errorf("%w (fix: shinsoku runs lists the records)", err))
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(stdout, rec)
	}
	renderRecord(stdout, term.PaletteFor(stdout, env.Environ), rec)
	return nil
}

func loadRecords(root string, n int, stderr io.Writer) []runrec.Record {
	names := runrec.List(root)
	var out []runrec.Record
	var bad []string
	var first error
	for i := len(names) - 1; i >= 0 && len(out) < n; i-- {
		r, err := runrec.Load(root, names[i])
		if err != nil {
			bad, first = append(bad, names[i]), cmp.Or(first, err)
			continue
		}
		out = append(out, r)
	}
	if len(bad) > 0 {
		fmt.Fprintf(stderr, "shinsoku: warning: skipped %s that cannot be read (%v)\n", plural(len(bad), "run record"), first)
	}
	return out
}

func listRuns(env Env, root string, n int, asJSON bool, stdout, stderr io.Writer) error {
	entries := []runsEntry{}
	for _, r := range loadRecords(root, n, stderr) {
		e := runsEntry{ID: r.ID, Kind: r.Kind, Gate: r.Gate, Task: r.Task, Commit: r.Git.Commit, Branch: r.Git.Branch, Dirty: r.Git.Dirty, Start: r.Start,
			Status: r.Status, WallMS: r.WallMS, CPUMS: r.CPUMS, PeakRSSKiB: r.PeakRSSKiB, Tests: len(r.Tests), Flaky: len(r.Flaky), HitRate: r.Cache.HitRate, SavedMS: r.Cache.SavedMS}
		for _, t := range r.Tests {
			if t.Outcome == "fail" {
				e.Failed++
			}
		}
		entries = append(entries, e)
	}
	if asJSON {
		return printJSON(stdout, runsDoc{Schema: "shinsoku.runs/1", Runs: entries})
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "no run records (fix: shinsoku run, or shinsoku test --shard i)")
		return nil
	}
	p := term.PaletteFor(stdout, env.Environ)
	now := env.Now()
	cols := []term.Col{{Head: "WHEN"}, {Head: "RUN"}, {Head: "REF"}, {Head: "BRANCH"}, {Head: "STATUS"}, {Head: "WALL", Right: true}, {Head: "CPU", Right: true},
		{Head: "MAX RSS", Right: true}, {Head: "TESTS", Right: true}, {Head: "FAILED", Right: true}, {Head: "CACHE", Right: true}}
	rows := make([][]string, len(entries))
	for i, e := range entries {
		ref := shortRef(e.Commit)
		if e.Dirty {
			ref += "+"
		}
		rows[i] = []string{term.Ago(now, e.Start), e.ID, cmp.Or(ref, "-"), cmp.Or(e.Branch, "-"), e.Status, term.Dur(e.WallMS), cpuCell(e.CPUMS), term.MB(e.PeakRSSKiB),
			strconv.Itoa(e.Tests), strconv.Itoa(e.Failed), cacheCell(e.HitRate, e.Tests)}
	}
	term.Table(stdout, p, cols, rows, func(row, col int, cell string) string {
		if col == 4 {
			return strings.Replace(cell, entries[row].Status, verdictPaint(p, entries[row].Status), 1)
		}
		return cell
	})
	return nil
}

func cacheCell(rate float64, tests int) string {
	if tests == 0 && rate == 0 {
		return "-"
	}
	return strconv.Itoa(int(rate*100+0.5)) + "%"
}

func renderRecord(w io.Writer, p term.Palette, r runrec.Record) {
	ref := cmp.Or(r.Git.Commit, "-")
	if r.Git.Dirty {
		ref += "+"
	}
	fmt.Fprintf(w, "%s  %s %s, %s, %s on %s\n", r.ID, r.Kind, cmp.Or(r.Task, r.Gate), verdictPaint(p, r.Status), ref, cmp.Or(r.Git.Branch, "-"))
	fmt.Fprintf(w, "wall %s, cpu %s, max rss %s, cache %d of %d packages (%s saved, est.)\n", term.Dur(r.WallMS), cpuCell(r.CPUMS), term.MB(r.PeakRSSKiB),
		r.Cache.Hits, r.Cache.Units, term.Dur(r.Cache.SavedMS))
	if f := r.FirstFailure; f != nil {
		fmt.Fprintf(w, "time to first failure %s (%s), order %s\n", term.Dur(f.AtMS), f.ID, cmp.Or(r.Order, "plan"))
	}
	rows := make([][]string, len(r.Steps))
	for i, s := range r.Steps {
		rows[i] = []string{s.ID, s.Status, term.Dur(s.WallMS), cpuCell(s.CPUMS), term.MB(s.PeakRSSKiB)}
	}
	fmt.Fprintln(w)
	term.Table(w, p, []term.Col{{Head: "STEP"}, {Head: "STATUS"}, {Head: "WALL", Right: true}, {Head: "CPU", Right: true}, {Head: "MAX RSS", Right: true}}, rows, nil)
	if len(r.Tests) > 0 {
		tests := r.Tests[:min(len(r.Tests), defaultTop)]
		rows = make([][]string, len(tests))
		for i, t := range tests {
			rows[i] = []string{t.Name, t.Outcome, term.Dur(t.MS), cmp.Or(t.Flaky, "-")}
		}
		fmt.Fprintln(w)
		term.Table(w, p, []term.Col{{Head: "SLOWEST TEST"}, {Head: "OUTCOME"}, {Head: "TIME", Right: true}, {Head: "FLAKY"}}, rows, nil)
	}
	for _, h := range r.Hints {
		fmt.Fprintf(w, "hint     %s: %s\n", h.Kind, h.Detail)
	}
}

func trends(records []runrec.Record, top int) trendsDoc {
	doc := trendsDoc{Schema: "shinsoku.runs.trends/1", Runs: len(records), Slowest: []trendTest{}, Flaky: []trendFlaky{}}
	series := map[[2]string]*trendTest{}
	type tally struct {
		failed, passed int
		commit         string
	}
	outcomes := map[[3]string]*tally{}
	rerun := map[[3]string]bool{}
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		key := flakyKey(r)
		for _, t := range r.Tests {
			id := [2]string{t.Package, t.Name}
			s := series[id]
			if s == nil {
				s = &trendTest{Name: t.Name, Package: t.Package}
				series[id] = s
			}
			s.Runs++
			s.LastMS = t.MS
			s.Series = append(s.Series, t.MS)
			if key == "" || (t.Outcome != "fail" && t.Outcome != "pass") {
				continue
			}
			k := [3]string{key, t.Package, t.Name}
			o := outcomes[k]
			if o == nil {
				o = &tally{commit: r.Git.Commit}
				outcomes[k] = o
			}
			if t.Outcome == "fail" {
				o.failed++
			} else {
				o.passed++
			}
		}
		for _, f := range r.Flaky {
			if k := [3]string{r.Git.Commit, f.Package, f.Name}; !rerun[k] {
				rerun[k] = true
				doc.Flaky = append(doc.Flaky, trendFlaky{Name: f.Name, Package: f.Package, Failed: f.Failed + 1, Passed: f.Passed, Commit: r.Git.Commit, Source: "rerun " + f.Label})
			}
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(outcomes), func(a, b [3]string) int {
		return cmp.Or(strings.Compare(a[2], b[2]), strings.Compare(a[1], b[1]), strings.Compare(a[0], b[0]))
	}) {
		if o := outcomes[k]; o.failed > 0 && o.passed > 0 {
			doc.Flaky = append(doc.Flaky, trendFlaky{Name: k[2], Package: k[1], Failed: o.failed, Passed: o.passed, Commit: o.commit, Source: "runs"})
		}
	}
	for _, s := range series {
		sorted := slices.Sorted(slices.Values(s.Series))
		s.MedianMS, s.MaxMS = sorted[len(sorted)/2], sorted[len(sorted)-1]
		doc.Slowest = append(doc.Slowest, *s)
	}
	slices.SortFunc(doc.Slowest, func(a, b trendTest) int {
		return cmp.Or(cmp.Compare(b.MedianMS, a.MedianMS), strings.Compare(a.Name, b.Name))
	})
	doc.Slowest = doc.Slowest[:min(len(doc.Slowest), top)]
	slices.SortStableFunc(doc.Flaky, func(a, b trendFlaky) int { return cmp.Compare(b.Failed, a.Failed) })
	return doc
}

func flakyKey(r runrec.Record) string {
	source := r.Git.Tree
	if source == "" && !r.Git.Dirty {
		source = r.Git.Commit
	}
	if source == "" {
		return ""
	}
	return strings.Join([]string{source, r.OS, r.Arch, r.Kind, r.Mode}, "\x00")
}

func runTrends(env Env, root string, window, top int, asJSON bool, stdout, stderr io.Writer) error {
	doc := trends(loadRecords(root, window, stderr), top)
	if asJSON {
		return printJSON(stdout, doc)
	}
	if doc.Runs == 0 {
		fmt.Fprintln(stdout, "no run records (fix: shinsoku run, or shinsoku test --shard i)")
		return nil
	}
	p := term.PaletteFor(stdout, env.Environ)
	fmt.Fprintf(stdout, "%s\n\n", plural(doc.Runs, "run record"))
	if len(doc.Slowest) == 0 {
		fmt.Fprintln(stdout, "no test recorded in these runs")
	}
	rows := make([][]string, len(doc.Slowest))
	for i, t := range doc.Slowest {
		rows[i] = []string{t.Name, strconv.Itoa(t.Runs), term.Dur(t.MedianMS), term.Dur(t.MaxMS), term.Dur(t.LastMS), term.Spark(t.Series)}
	}
	if len(rows) > 0 {
		term.Table(stdout, p, []term.Col{{Head: "SLOWEST TEST"}, {Head: "RUNS", Right: true}, {Head: "MEDIAN", Right: true}, {Head: "MAX", Right: true}, {Head: "LAST", Right: true}, {Head: "SERIES"}}, rows, nil)
	}
	if len(doc.Flaky) == 0 {
		fmt.Fprintln(stdout, "\nno flaky test: none failed and passed on one commit")
		return nil
	}
	rows = make([][]string, len(doc.Flaky))
	for i, f := range doc.Flaky {
		rows[i] = []string{f.Name, strconv.Itoa(f.Failed) + "/" + strconv.Itoa(f.Failed+f.Passed), cmp.Or(shortRef(f.Commit), "-"), f.Source}
	}
	fmt.Fprintln(stdout)
	term.Table(stdout, p, []term.Col{{Head: "FLAKY TEST"}, {Head: "FAILED", Right: true}, {Head: "REF"}, {Head: "SOURCE"}}, rows, nil)
	return nil
}
