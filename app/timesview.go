package app

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
)

const (
	trendColumn  = 4
	defaultTop   = 10
	defaultTrend = 5
)

func isTimesMerge(args []string) bool {
	if len(args) > 0 && args[0] == "merge" {
		return true
	}
	return hasFlag(args, "out") || hasFlag(args, "keep-plans") || hasFlag(args, "task")
}

var timesViewOptions = []option{
	{[]string{"top"}, "<n>", "how many rows to show (default " + strconv.Itoa(defaultTop) + ")"},
	{[]string{"sort"}, "<wall|cpu>", "order by the latest wall time (default) or, with --steps, the CPU time"},
	{[]string{"runs"}, "<n>", "how many recent runs the trend reads (default " + strconv.Itoa(defaultTrend) + ")"},
	{[]string{"steps"}, "", "show steps instead of packages and tests"},
	{[]string{"packages"}, "", "show packages only"},
	{[]string{"tests"}, "", "show tests only"},
	jsonOption,
}

type timeRow struct {
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	WallMS  int64   `json:"wall_ms"`
	CPUMS   int64   `json:"cpu_ms,omitempty"`
	PrevMS  int64   `json:"prev_ms,omitempty"`
	Trend   *int64  `json:"trend_pct,omitempty"`
	Series  []int64 `json:"series_ms"`
	sortKey int64
}

type timeSeries struct {
	kind string
	wall []int64
	cpu  []int64
}

func timesViewCmd(env Env, args []string, stdout io.Writer) error {
	c := timesCommand
	fs := flagSet(c)
	top := fs.Int("top", defaultTop, "")
	sortBy := fs.String("sort", "wall", "")
	trendRuns := fs.Int("runs", defaultTrend, "")
	steps := fs.Bool("steps", false, "")
	onlyPkgs := fs.Bool("packages", false, "")
	onlyTests := fs.Bool("tests", false, "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	filter, err := oneOptional(positional, "package or test filter")
	if err != nil {
		return err
	}
	switch {
	case *top < 1 || *trendRuns < 1:
		return badUsage("--top and --runs must be at least 1")
	case *sortBy != "wall" && *sortBy != "cpu":
		return badUsage(fmt.Sprintf("--sort %q: use wall or cpu", *sortBy))
	case *sortBy == "cpu" && !*steps:
		return badUsage("--sort cpu needs --steps: CPU time is recorded per step, not per package or test")
	case *steps && (*onlyPkgs || *onlyTests):
		return badUsage("--steps cannot be combined with --packages or --tests")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	runs, err := env.pastRuns()
	if err != nil {
		return err
	}
	runs = lastRuns(runs, *trendRuns)
	var rows []timeRow
	if *steps {
		rows = stepRows(runs, filter, *sortBy)
	} else {
		rows = unitRows(env, runs, filter, *onlyPkgs, *onlyTests)
	}
	slices.SortStableFunc(rows, func(a, b timeRow) int {
		if a.sortKey != b.sortKey {
			return int(b.sortKey - a.sortKey)
		}
		return strings.Compare(a.Name, b.Name)
	})
	rows = rows[:min(len(rows), *top)]
	failures := firstFailureRows(runs)
	if *asJSON {
		return printJSON(stdout, timesDoc{Times: rows, FirstFailures: failures})
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "no times recorded (fix: shinsoku run a split step)")
	} else {
		renderTimes(stdout, term.PaletteFor(stdout, env.Environ), rows, *steps)
	}
	for _, f := range failures {
		fmt.Fprintf(stdout, "time to first failure %s in %s, run %s, order %s\n", term.Dur(f.AtMS), f.Step, f.Run, f.Order)
	}
	return nil
}

type firstFailureRow struct {
	Run   string `json:"run"`
	Step  string `json:"step"`
	AtMS  int64  `json:"at_ms"`
	Order string `json:"order"`
}

func firstFailureRows(runs []pastRun) []firstFailureRow {
	rows := []firstFailureRow{}
	for i := len(runs) - 1; i >= 0; i-- {
		if f := runs[i].report.FirstFailure; f != nil {
			rows = append(rows, firstFailureRow{Run: runs[i].report.Name, Step: f.ID, AtMS: f.AtMS, Order: cmp.Or(runs[i].report.Order, "plan")})
		}
	}
	return rows
}

func unitRows(env Env, runs []pastRun, filter string, onlyPkgs, onlyTests bool) []timeRow {
	series := map[string][]int64{}
	for _, run := range runs {
		seen := map[string]int64{}
		for _, s := range run.report.Steps {
			if got, ok := run.results(env, s); ok {
				for unit, d := range got.Times {
					seen[unit] = d.Milliseconds()
				}
			}
		}
		for unit, ms := range seen {
			series[unit] = append(series[unit], ms)
		}
	}
	var rows []timeRow
	for unit, ms := range series {
		kind := "pkg"
		if strings.Contains(unit, " ") {
			kind = "test"
		}
		if (onlyPkgs && kind != "pkg") || (onlyTests && kind != "test") || !strings.Contains(unit, filter) {
			continue
		}
		rows = append(rows, newTimeRow(kind, unit, ms))
	}
	return rows
}

func stepRows(runs []pastRun, filter, sortBy string) []timeRow {
	series := map[string]*timeSeries{}
	for _, run := range runs {
		group := map[string][]schema.StepRun{}
		for _, s := range run.report.Steps {
			if s.Status == schema.StatusSkipped || s.Status == schema.StatusUnaffected {
				continue
			}
			id := s.ID
			if s.SplitOf != "" {
				id = s.SplitOf
			}
			group[id] = append(group[id], s)
		}
		for id, members := range group {
			wall, cpu := stepWalls(members)
			if series[id] == nil {
				series[id] = &timeSeries{kind: "step"}
			}
			series[id].wall = append(series[id].wall, wall)
			series[id].cpu = append(series[id].cpu, cpu)
		}
	}
	var rows []timeRow
	for id, ts := range series {
		if !strings.Contains(id, filter) {
			continue
		}
		key := ts.wall
		if sortBy == "cpu" {
			key = ts.cpu
		}
		row := newTimeRow("step", id, key)
		row.WallMS, row.CPUMS = ts.wall[len(ts.wall)-1], ts.cpu[len(ts.cpu)-1]
		rows = append(rows, row)
	}
	return rows
}

func newTimeRow(kind, name string, series []int64) timeRow {
	latest := series[len(series)-1]
	row := timeRow{Kind: kind, Name: name, WallMS: latest, Series: series, sortKey: latest}
	if len(series) > 1 {
		prev := slices.Clone(series[:len(series)-1])
		slices.Sort(prev)
		row.PrevMS = prev[(len(prev)-1)/2]
		if row.PrevMS > 0 {
			pct := (latest - row.PrevMS) * 100 / row.PrevMS
			row.Trend = &pct
		}
	}
	return row
}

func renderTimes(w io.Writer, p term.Palette, rows []timeRow, steps bool) {
	cols := []term.Col{{Head: "KIND"}, {Head: "NAME"}, {Head: "WALL", Right: true}, {Head: "PREV", Right: true}, {Head: "TREND", Right: true}, {Head: "LAST RUNS"}}
	if steps {
		cols = []term.Col{{Head: "STEP"}, {Head: "WALL", Right: true}, {Head: "CPU", Right: true}, {Head: "PREV", Right: true}, {Head: "TREND", Right: true}, {Head: "LAST RUNS"}}
	}
	body := make([][]string, len(rows))
	for i, r := range rows {
		prev, trend := "-", "-"
		if r.PrevMS > 0 {
			prev, trend = term.Dur(r.PrevMS), term.Trend(r.sortKey, r.PrevMS)
		}
		if steps {
			body[i] = []string{r.Name, term.Dur(r.WallMS), cpuCell(r.CPUMS), prev, trend, term.Spark(r.Series)}
			continue
		}
		body[i] = []string{r.Kind, r.Name, term.Dur(r.WallMS), prev, trend, term.Spark(r.Series)}
	}
	term.Table(w, p, cols, body, func(row, col int, cell string) string {
		if col != trendColumn || rows[row].Trend == nil {
			return cell
		}
		switch pct := *rows[row].Trend; {
		case pct >= 10:
			return p.Red(cell)
		case pct <= -10:
			return p.Green(cell)
		}
		return cell
	})
}
