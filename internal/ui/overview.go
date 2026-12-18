package ui

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/insight"
)

type overviewPoint struct {
	N      int       `json:"n"`
	Commit string    `json:"commit"`
	Start  time.Time `json:"start"`
	WallMS int64     `json:"wall_ms"`
	PlanMS int64     `json:"plan_ms"`
	Status string    `json:"status"`
}

type overviewPlan struct {
	Run        int    `json:"run"`
	Shards     int    `json:"shards"`
	Step       string `json:"step"`
	Unit       string `json:"unit"`
	UnitMS     int64  `json:"unit_ms"`
	Whole      bool   `json:"whole"`
	Sentence   string `json:"sentence"`
	CurrentMS  int64  `json:"current_ms"`
	EstimateMS int64  `json:"estimate_ms"`
	Finding    int    `json:"finding"`
}

type overviewItem struct {
	N      int    `json:"n"`
	Title  string `json:"title"`
	Impact string `json:"impact"`
}

type overviewFailed struct {
	Name string `json:"name"`
	Runs int    `json:"runs"`
}

type overviewDoc struct {
	Empty       bool             `json:"empty"`
	Branch      string           `json:"branch"`
	Headline    string           `json:"headline"`
	Latest      *overviewPoint   `json:"latest"`
	Plan        *overviewPlan    `json:"plan"`
	Series      []overviewPoint  `json:"series"`
	Slower      []overviewItem   `json:"slower"`
	Runs        int              `json:"runs"`
	FailedRuns  int              `json:"failed_runs"`
	FailedTests []overviewFailed `json:"failed_tests"`
	Flaky       int              `json:"flaky"`
}

func pointOf(r Run) overviewPoint {
	return overviewPoint{N: r.N, Commit: r.Commit, Start: r.Start, WallMS: r.WallMS, PlanMS: r.PlanMS, Status: r.Status}
}

func isFailure(kind string) bool {
	return kind == KindTestFailure || kind == KindTestTimeout || kind == insight.KindFlaky
}

func planOf(r Run, all []Finding) *overviewPlan {
	sh, ok := slowest(r)
	if !ok || sh.WallMS == 0 {
		return nil
	}
	var sum int64
	for _, s := range r.Shards {
		sum += s.WallMS
	}
	units := r.Tests
	if len(units) == 0 {
		units = r.Packages
	}
	ms := make([]int64, 0, len(units))
	for _, u := range units {
		ms = append(ms, u.MS)
	}
	slices.SortFunc(ms, func(a, b int64) int { return cmp.Compare(b, a) })
	var second int64
	if len(ms) > 1 {
		second = ms[1]
	}
	est := min(sh.WallMS, max(second, sum/int64(len(r.Shards))))
	p := &overviewPlan{Run: r.N, Shards: len(r.Shards), Step: sh.Step, Unit: sh.TopUnit, UnitMS: sh.TopMS, Whole: sh.Whole, CurrentMS: sh.WallMS, EstimateMS: est}
	for _, f := range all {
		first, _, _ := strings.Cut(f.Subject, ", ")
		if f.State == StateOpen && sh.TopUnit != "" && first == sh.TopUnit && !isFailure(f.Kind) {
			p.Finding = f.N
			break
		}
	}
	switch {
	case sh.TopUnit == "":
		p.Sentence = fmt.Sprintf("Shard %s is the slowest at %s.", sh.Step, dur(sh.WallMS))
	case sh.Whole:
		p.Sentence = fmt.Sprintf("%s takes %s of the %s this shard needs, so the shard cannot get faster until the unit is split.", short(sh.TopUnit), dur(sh.TopMS), dur(sh.WallMS))
	default:
		p.Sentence = fmt.Sprintf("%s is the longest unit of the slowest shard: %s of %s.", short(sh.TopUnit), dur(sh.TopMS), dur(sh.WallMS))
	}
	return p
}

func (a *App) overview(c *Corpus, _ *http.Request) (any, error) {
	p := a.src.Project
	d := overviewDoc{Branch: p.DefaultBranch, Series: []overviewPoint{}, Slower: []overviewItem{}, FailedTests: []overviewFailed{}, Flaky: len(a.FlakyTests())}
	if len(c.Runs) == 0 {
		d.Empty = true
		return d, nil
	}
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	def := func(r Run) bool { return r.Branch == p.DefaultBranch }
	pool := def
	if _, ok := c.Latest(def); !ok {
		pool = nil
	}
	var line []Run
	for _, r := range c.Runs {
		if pool == nil || pool(r) {
			line = append(line, r)
		}
	}
	latest := line[len(line)-1]
	lp := pointOf(latest)
	d.Latest = &lp
	for _, r := range line[max(0, len(line)-20):] {
		d.Series = append(d.Series, pointOf(r))
	}
	if full, ok := c.Latest(func(r Run) bool { return (pool == nil || pool(r)) && r.Full && len(r.Shards) > 0 }); ok {
		d.Plan = planOf(full, all)
	}
	for _, f := range all {
		if f.State == StateOpen && !isFailure(f.Kind) && len(d.Slower) < 2 {
			d.Slower = append(d.Slower, overviewItem{N: f.N, Title: f.Title, Impact: f.Impact})
		}
	}
	counts := map[string]int{}
	for _, r := range Basis(c, p, a.now()) {
		d.Runs++
		if r.Status == "failed" {
			d.FailedRuns++
		}
		seenTest := map[string]bool{}
		for _, sh := range r.Shards {
			for _, name := range sh.Failed {
				if !seenTest[name] {
					seenTest[name] = true
					counts[name]++
				}
			}
		}
	}
	for name, n := range counts {
		d.FailedTests = append(d.FailedTests, overviewFailed{Name: name, Runs: n})
	}
	slices.SortFunc(d.FailedTests, func(x, y overviewFailed) int {
		return cmp.Or(cmp.Compare(y.Runs, x.Runs), strings.Compare(x.Name, y.Name))
	})
	d.FailedTests = d.FailedTests[:min(3, len(d.FailedTests))]
	d.Headline = a.headline(latest, d, all)
	return d, nil
}

func (a *App) headline(latest Run, d overviewDoc, all []Finding) string {
	where := d.Branch
	if latest.Status == "failed" {
		for _, sh := range latest.Shards {
			if len(sh.Failed) > 0 {
				return fmt.Sprintf("%s failed in #%d on %s", short(sh.Failed[0]), latest.N, where)
			}
		}
		return fmt.Sprintf("Run #%d failed on %s", latest.N, where)
	}
	for _, f := range all {
		if f.State != StateOpen {
			continue
		}
		if d.Plan != nil && d.Plan.Whole {
			return fmt.Sprintf("One test sets a %s floor for full runs on %s", dur(d.Plan.UnitMS), where)
		}
		return f.Title + ": " + f.Impact
	}
	return fmt.Sprintf("Runs on %s are within plan", where)
}
