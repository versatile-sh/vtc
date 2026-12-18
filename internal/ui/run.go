package ui

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/versatile-sh/vtc/internal/insight"
)

const maxLeaves = 5

type rnLeaf struct {
	Name      string `json:"name"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Timeout   bool   `json:"timeout"`
}

type rnFailure struct {
	Name      string   `json:"name"`
	Package   string   `json:"package"`
	Test      string   `json:"test"`
	Step      string   `json:"step"`
	ElapsedMS int64    `json:"elapsed_ms"`
	Timeout   bool     `json:"timeout"`
	Excerpt   []string `json:"excerpt"`
	Leaves    []rnLeaf `json:"leaves"`
	Command   string   `json:"command"`
	Finding   int      `json:"finding"`
	Runs      []int    `json:"runs"`
	Prompt    *Prompt  `json:"prompt"`
}

type rnRecovered struct {
	Name     string `json:"name"`
	Step     string `json:"step"`
	Attempts int    `json:"attempts"`
	Label    string `json:"label,omitempty"`
	Finding  int    `json:"finding"`
}

type rnMetrics struct {
	WallMS     int64 `json:"wall_ms"`
	PlanMS     int64 `json:"plan_ms"`
	WorkMS     int64 `json:"work_ms"`
	EstimateMS int64 `json:"estimate_ms"`
	Shards     int   `json:"shards"`
	Tests      int   `json:"tests"`
	Failed     int   `json:"failed"`
	Packages   int   `json:"packages"`
	Retries    int   `json:"retries"`
	Attempts   int   `json:"attempts"`
}

type rnRow struct {
	Shard
	Workload string `json:"workload"`
}

type rnBrief struct {
	N         int    `json:"n"`
	Commit    string `json:"commit"`
	Branch    string `json:"branch"`
	Status    string `json:"status"`
	WallMS    int64  `json:"wall_ms"`
	PlanMS    int64  `json:"plan_ms"`
	Shards    int    `json:"shards"`
	Failed    int    `json:"failed"`
	Timeouts  int    `json:"timeouts"`
	Recovered int    `json:"recovered"`
}

type rnDoc struct {
	Run       Run           `json:"run"`
	Title     string        `json:"title"`
	Current   rnBrief       `json:"current"`
	Previous  *rnBrief      `json:"previous"`
	Failures  []rnFailure   `json:"failures"`
	Recovered []rnRecovered `json:"recovered"`
	Metrics   rnMetrics     `json:"metrics"`
	Rows      []rnRow       `json:"rows"`
	Slowest   string        `json:"slowest"`
	Limiting  bool          `json:"limiting"`
}

func (a *App) run(c *Corpus, r *http.Request) (any, error) {
	run, ok := c.Get(r.PathValue("ref"))
	if !ok {
		return nil, errNotFound
	}
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	failures := a.rnFailures(run, all, c)
	doc := rnDoc{Run: run, Failures: failures, Recovered: rnRecoveredOf(run, all), Rows: []rnRow{}}
	doc.Title = rnTitle(run, failures)
	doc.Current = rnBriefOf(run, failures, len(doc.Recovered))
	doc.Metrics = rnMetricsOf(run)
	if prev, ok := rnPrevious(c, run); ok {
		pf := []rnFailure{}
		if rnHasFailed(prev) {
			pf = a.rnFailures(prev, nil, c)
		}
		b := rnBriefOf(prev, pf, len(rnRecoveredOf(prev, nil)))
		doc.Previous = &b
	}
	var slow Shard
	for _, sh := range run.Shards {
		doc.Rows = append(doc.Rows, rnRow{Shard: sh, Workload: rnWorkload(sh)})
		if sh.WallMS >= slow.WallMS {
			slow = sh
		}
	}
	doc.Slowest, doc.Limiting = slow.Step, slow.TopUnit != ""
	return doc, nil
}

func rnHasFailed(run Run) bool {
	for _, sh := range run.Shards {
		if len(sh.Failed) > 0 {
			return true
		}
	}
	return false
}

func rnPrevious(c *Corpus, run Run) (Run, bool) {
	for i := len(c.Runs) - 1; i >= 0; i-- {
		p := c.Runs[i]
		if p.N < run.N && p.Gate == run.Gate && p.Branch == run.Branch && p.Kind == run.Kind && p.Task == run.Task {
			return p, true
		}
	}
	return Run{}, false
}

func rnWorkload(sh Shard) string {
	switch {
	case sh.TopUnit != "" && (sh.Whole || sh.Packages <= 1):
		return short(sh.TopUnit)
	case sh.Packages > 0:
		return fmt.Sprintf("%d packages", sh.Packages)
	case sh.TopUnit != "":
		return short(sh.TopUnit)
	}
	return ""
}

func rnBriefOf(run Run, failures []rnFailure, recovered int) rnBrief {
	b := rnBrief{N: run.N, Commit: run.Commit, Branch: run.Branch, Status: run.Status, WallMS: run.WallMS, PlanMS: run.PlanMS,
		Shards: len(run.Shards), Failed: len(failures), Recovered: recovered}
	for _, f := range failures {
		if f.Timeout {
			b.Timeouts++
		}
	}
	return b
}

func rnMetricsOf(run Run) rnMetrics {
	m := rnMetrics{WallMS: run.WallMS, PlanMS: run.PlanMS, Shards: len(run.Shards), Tests: len(run.Tests), Packages: len(run.Packages)}
	for _, sh := range run.Shards {
		m.WorkMS += sh.WallMS
		m.EstimateMS += sh.EstimateMS
		m.Failed += len(sh.Failed)
	}
	for _, t := range run.Tests {
		m.Retries += t.Retries
	}
	m.Attempts = m.Tests + m.Retries
	return m
}

var numberWords = []string{"Zero", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"}

func rnTitle(run Run, failures []rnFailure) string {
	n := 0
	steps := map[string]bool{}
	timeouts := 0
	for _, sh := range run.Shards {
		n += len(sh.Failed)
		if len(sh.Failed) > 0 {
			steps[sh.Step] = true
		}
	}
	for _, f := range failures {
		if f.Timeout {
			timeouts++
		}
	}
	switch {
	case run.Status == "cancelled":
		return "Run cancelled"
	case len(run.Missing) == 1:
		return fmt.Sprintf("Shard %d of %d left no record", run.Missing[0], run.ShardsOf)
	case len(run.Missing) > 1:
		return fmt.Sprintf("%d of %d shards left no record", len(run.Missing), run.ShardsOf)
	case n > 0:
		count := fmt.Sprint(n)
		if n < len(numberWords) {
			count = numberWords[n]
		}
		verb := "failed"
		if timeouts == n {
			verb = "timed out"
		}
		where := ""
		for step := range steps {
			where = " on " + step
		}
		if len(steps) > 1 {
			where = fmt.Sprintf(" on %d shards", len(steps))
		}
		return fmt.Sprintf("%s %s %s%s", count, plural(n, "test", "tests"), verb, where)
	case run.Status == "failed":
		return "Run failed without a failed test"
	case run.Status == "passed" && len(run.Tests) > 0:
		return fmt.Sprintf("All %d tests passed", len(run.Tests))
	case run.Status == "passed" && len(run.Packages) > 0:
		return fmt.Sprintf("All %d packages passed", len(run.Packages))
	}
	return "Run " + run.Status
}

func rnRecoveredOf(run Run, all []Finding) []rnRecovered {
	out := []rnRecovered{}
	seen := map[string]bool{}
	for _, t := range run.Tests {
		if t.Outcome == "fail" || (t.Retries == 0 && t.Flaky == "") {
			continue
		}
		seen[t.Name] = true
		out = append(out, rnRecovered{Name: t.Name, Step: t.Step, Attempts: t.Retries + 1, Label: t.Flaky, Finding: rnFlakyFinding(all, t.Name)})
	}
	for _, f := range run.Flaky {
		name := f.Package + "." + f.Name
		if seen[name] {
			continue
		}
		out = append(out, rnRecovered{Name: name, Attempts: f.Failed + 1, Label: f.Label, Finding: rnFlakyFinding(all, name)})
	}
	return out
}

func rnFlakyFinding(all []Finding, name string) int {
	for _, f := range all {
		if f.Kind == insight.KindFlaky && f.Subject == name {
			return f.N
		}
	}
	return 0
}

func rnFailureFinding(all []Finding, name string) (Finding, bool) {
	for _, f := range all {
		switch f.Kind {
		case KindTestFailure, KindTestTimeout, insight.KindFlaky:
			if f.Subject == name {
				return f, true
			}
		}
	}
	return Finding{}, false
}

func (a *App) rnFailures(run Run, all []Finding, c *Corpus) []rnFailure {
	out := []rnFailure{}
	for _, sh := range run.Shards {
		if len(sh.Failed) == 0 {
			continue
		}
		detail, err := Step(a.src.Root, sh.Record, stepOfRecord(run, sh))
		for _, name := range sh.Failed {
			pkg, test := splitTest(name)
			if test == "" {
				pkg, test = name, name
			}
			f := rnFailure{Name: name, Package: pkg, Test: test, Step: sh.Step, Excerpt: []string{}, Leaves: []rnLeaf{}, Runs: []int{}}
			for _, u := range run.Tests {
				if u.Name == name && u.Step == sh.Step {
					f.ElapsedMS = u.MS
				}
			}
			if err == nil {
				for _, t := range detail.Failures {
					switch {
					case t.Package == pkg && t.Name == test:
						f.Excerpt, f.Timeout = t.Excerpt, t.Timeout
						f.ElapsedMS = max(f.ElapsedMS, t.ElapsedMS)
					case t.Package == pkg && strings.HasPrefix(t.Name, test+"/") && len(f.Leaves) < maxLeaves:
						f.Leaves = append(f.Leaves, rnLeaf{Name: strings.TrimPrefix(t.Name, test+"/"), ElapsedMS: t.ElapsedMS, Timeout: t.Timeout})
					}
				}
			}
			f.Command = fmt.Sprintf("go test %s -count=1 -run '%s' -v", packageDir(pkg, a.src.Project.Module), anchored(test))
			if fd, ok := rnFailureFinding(all, name); ok {
				p := PromptFor(fd, c, a.src.Project)
				f.Finding, f.Runs, f.Prompt = fd.N, fd.Runs, &p
				if f.Runs == nil {
					f.Runs = []int{}
				}
			}
			out = append(out, f)
		}
	}
	return out
}
