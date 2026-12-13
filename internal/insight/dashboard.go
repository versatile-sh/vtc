package insight

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Tools a test is filed under in the dashboard, from the splitter of its step.
const (
	ToolGo         = "go"
	ToolPlaywright = "playwright"
	ToolOther      = "other"
)

// DashboardTests is how many tests the dashboard follows across runs.
const DashboardTests = 50

// Dashboard is the history view of report --html: one point per run, the series of the tests that matter, and the
// analysis of the last run, which is the same Report as report.json.
type Dashboard struct {
	Schema int          `json:"schema"`
	Runs   []RunPoint   `json:"runs"`
	Tests  []TestSeries `json:"tests"`
	Report Report       `json:"report"`
}

// RunPoint is one run of the history: its wall and test time, cache hit rate and shard balance.
type RunPoint struct {
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Start   time.Time `json:"start"`
	WallMS  int64     `json:"wall_ms"`
	TestMS  int64     `json:"test_ms"`
	HitRate float64   `json:"hit_rate"`
	Shards  []Balance `json:"shards"`
}

// TestSeries is one test across the runs: its time per run (-1 where it did not run), failures and flip rate.
type TestSeries struct {
	Name     string  `json:"name"`
	Package  string  `json:"package,omitempty"`
	Tool     string  `json:"tool"`
	MS       []int64 `json:"ms"`
	Failed   int     `json:"failed"`
	Runs     int     `json:"runs"`
	FlipRate float64 `json:"flip_rate"`
}

// BuildDashboard turns runs of one gate, oldest first, into the history view; flaky is the flaky view's list.
func BuildDashboard(runs []Run, flaky []Flaky, top int) Dashboard {
	d := Dashboard{Schema: Schema, Runs: []RunPoint{}, Tests: []TestSeries{}}
	if len(runs) == 0 {
		d.Report = Analyze(Run{}, nil, flaky, Options{Top: top})
		return d
	}
	type cell struct {
		ms   int64
		fail bool
		ran  bool
	}
	series := map[string][]cell{}
	meta := map[string]TestSeries{}
	for i, run := range runs {
		one := Analyze(run, nil, nil, Options{Top: 1})
		d.Runs = append(d.Runs, RunPoint{Name: run.Report.Name, Status: string(run.Report.Status), Start: run.Report.Start,
			WallMS: run.Report.WallMS, TestMS: one.Run.TestMS, HitRate: one.Cache.HitRate, Shards: one.Shards})
		for _, st := range run.Report.Steps {
			got, ok := run.Results[st.ID]
			if !ok {
				continue
			}
			failed := map[string]bool{}
			for _, t := range got.Tests {
				failed[t.Name] = t.Result == "fail"
			}
			for key, dur := range got.Times {
				name, pkg := key, ""
				if st.Splitter == goSplitter {
					p, test, isTest := strings.Cut(key, " ")
					if !isTest {
						continue
					}
					name, pkg = p+"."+test, p
				}
				if series[name] == nil {
					series[name] = make([]cell, len(runs))
					meta[name] = TestSeries{Name: name, Package: pkg, Tool: toolOf(st.Splitter)}
				}
				series[name][i] = cell{ms: dur.Milliseconds(), fail: failed[name], ran: true}
			}
		}
	}
	for name, cells := range series {
		t := meta[name]
		t.MS = make([]int64, len(cells))
		var prev *cell
		flips := 0
		for i := range cells {
			c := cells[i]
			t.MS[i] = -1
			if !c.ran {
				continue
			}
			t.MS[i] = c.ms
			t.Runs++
			if c.fail {
				t.Failed++
			}
			if prev != nil && prev.fail != c.fail {
				flips++
			}
			prev = &cells[i]
		}
		if t.Runs > 1 {
			t.FlipRate = round(float64(flips) / float64(t.Runs-1))
		}
		meta[name] = t
	}
	all := make([]TestSeries, 0, len(meta))
	for _, t := range meta {
		all = append(all, t)
	}
	last := func(t TestSeries) int64 { return t.MS[len(t.MS)-1] }
	slices.SortFunc(all, func(a, b TestSeries) int {
		return cmp.Or(cmp.Compare(b.FlipRate, a.FlipRate), cmp.Compare(last(b), last(a)), strings.Compare(a.Name, b.Name))
	})
	flipping := 0
	for flipping < len(all) && all[flipping].FlipRate > 0 {
		flipping++
	}
	rest := all[flipping:]
	slices.SortFunc(rest, func(a, b TestSeries) int {
		return cmp.Or(cmp.Compare(last(b), last(a)), strings.Compare(a.Name, b.Name))
	})
	d.Tests = all[:min(DashboardTests, len(all))]
	d.Report = Analyze(runs[len(runs)-1], runs[:len(runs)-1], flaky, Options{Top: top})
	return d
}

func toolOf(splitter string) string {
	switch splitter {
	case goSplitter:
		return ToolGo
	case ToolPlaywright:
		return ToolPlaywright
	}
	return ToolOther
}

// Summary writes the top findings as Markdown for a CI step summary.
func Summary(r Report, n int) string {
	var b strings.Builder
	b.WriteString("### Test profile of run " + r.Run.Name + "\n\n")
	if len(r.Findings) == 0 {
		b.WriteString("No finding crossed a threshold.\n")
		return b.String()
	}
	b.WriteString("| finding | subject | at stake | fix |\n|---|---|---|---|\n")
	for _, f := range r.Findings[:min(n, len(r.Findings))] {
		b.WriteString("| " + f.Kind + " | " + strings.ReplaceAll(f.Subject, "|", "\\|") + " | " + dur(f.ImpactMS) + " | " + strings.ReplaceAll(f.Fix, "|", "\\|") + " |\n")
	}
	return b.String()
}
