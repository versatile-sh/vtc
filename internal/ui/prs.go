package ui

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type prRow struct {
	Branch    string    `json:"branch"`
	Subject   string    `json:"subject,omitempty"`
	Run       int       `json:"run"`
	Commit    string    `json:"commit"`
	Status    string    `json:"status"`
	Start     time.Time `json:"start"`
	Runs      int       `json:"runs"`
	WallMS    int64     `json:"wall_ms"`
	MedianMS  int64     `json:"base_median_ms"`
	BaseRun   int       `json:"base_run"`
	Added     int       `json:"added"`
	Removed   int       `json:"removed"`
	TestCount int       `json:"tests"`
}

type prsDoc struct {
	DefaultBranch string  `json:"default_branch"`
	Branches      []prRow `json:"branches"`
}

type testChange struct {
	Name      string `json:"name"`
	Change    string `json:"change"`
	BaseState string `json:"base"`
	State     string `json:"branch"`
	BaseMS    int64  `json:"base_ms"`
	MS        int64  `json:"ms"`
}

type prMetrics struct {
	WallMS       int64 `json:"wall_ms"`
	BaseWallMS   int64 `json:"base_wall_ms"`
	MedianMS     int64 `json:"base_median_ms"`
	Tests        int   `json:"tests"`
	BaseTests    int   `json:"base_tests"`
	Failures     int   `json:"failures"`
	NewFailures  int   `json:"new_failures"`
	BaseFailures int   `json:"base_failures"`
	Retries      int   `json:"retries"`
	BaseRetries  int   `json:"base_retries"`
}

type prAccounting struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Same    int      `json:"same"`
}

type prRun struct {
	N      int       `json:"n"`
	Status string    `json:"status"`
	WallMS int64     `json:"wall_ms"`
	Start  time.Time `json:"start"`
}

type prDoc struct {
	DefaultBranch string       `json:"default_branch"`
	Branch        string       `json:"branch"`
	Subject       string       `json:"subject,omitempty"`
	Run           Run          `json:"run"`
	Base          *Run         `json:"base,omitempty"`
	Runs          []prRun      `json:"runs"`
	Metrics       prMetrics    `json:"metrics"`
	Accounting    prAccounting `json:"accounting"`
	Changes       []testChange `json:"changes"`
	MoreChanges   int          `json:"more_changes"`
	Check         string       `json:"check"`
	Verdict       string       `json:"verdict"`
}

const maxChanges = 200

func wallMedian(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

func (a *App) subject(ctx context.Context, commit string) string {
	if a.src.Git == nil || commit == "" {
		return ""
	}
	return a.src.Git.Subject(ctx, commit)
}

func baseOf(c *Corpus, def string, r Run) (Run, int64, bool) {
	var walls []int64
	var base Run
	found := false
	for _, o := range c.Runs {
		if o.Branch == def && scopeOf(o) == scopeOf(r) {
			walls = append(walls, o.WallMS)
			base, found = o, true
		}
	}
	return base, wallMedian(walls), found
}

func testSet(r Run) map[string]string {
	out := make(map[string]string, len(r.Tests))
	for _, t := range r.Tests {
		out[t.Name] = t.Outcome
	}
	return out
}

func diffNames(a, b map[string]string) (only []string, same int) {
	for n := range a {
		if _, ok := b[n]; ok {
			same++
		} else {
			only = append(only, n)
		}
	}
	slices.Sort(only)
	return only, same
}

func (a *App) prs(c *Corpus, req *http.Request) (any, error) {
	def := a.src.Project.DefaultBranch
	d := prsDoc{DefaultBranch: def, Branches: []prRow{}}
	seen := map[string]bool{}
	count := map[string]int{}
	for _, r := range c.Runs {
		count[r.Branch]++
	}
	for i := len(c.Runs) - 1; i >= 0; i-- {
		r := c.Runs[i]
		if r.Branch == "" || r.Branch == def || seen[r.Branch] {
			continue
		}
		seen[r.Branch] = true
		row := prRow{Branch: r.Branch, Subject: a.subject(req.Context(), r.Commit), Run: r.N, Commit: r.Commit, Status: r.Status, Start: r.Start,
			Runs: count[r.Branch], WallMS: r.WallMS, TestCount: len(r.Tests)}
		if base, med, ok := baseOf(c, def, r); ok {
			row.MedianMS, row.BaseRun = med, base.N
			added, _ := diffNames(testSet(r), testSet(base))
			removed, _ := diffNames(testSet(base), testSet(r))
			row.Added, row.Removed = len(added), len(removed)
		}
		d.Branches = append(d.Branches, row)
	}
	return d, nil
}

func countOutcomes(r Run) (fails, retries int) {
	for _, t := range r.Tests {
		if t.Outcome == "fail" {
			fails++
		}
		retries += t.Retries
	}
	return fails, retries
}

func changeOf(base, now string, baseMS, ms int64) string {
	switch {
	case base == "" && now != "":
		return "New"
	case now == "" && base != "":
		return "Removed"
	case base != "fail" && now == "fail":
		return "Newly failing"
	case base == "fail" && now != "fail":
		return "Fixed"
	case base != now:
		return "Outcome changed"
	case ms > baseMS*5/4 && ms-baseMS > 1000:
		return "Slower"
	case baseMS > ms*5/4 && baseMS-ms > 1000:
		return "Faster"
	}
	return "Unchanged"
}

func (a *App) pr(c *Corpus, r *http.Request) (any, error) {
	branch := r.PathValue("branch")
	def := a.src.Project.DefaultBranch
	run, ok := c.Latest(func(x Run) bool { return x.Branch == branch })
	if !ok || branch == def {
		return nil, errNotFound
	}
	d := prDoc{DefaultBranch: def, Branch: branch, Subject: a.subject(r.Context(), run.Commit), Run: run, Runs: []prRun{}, Changes: []testChange{}}
	for i := len(c.Runs) - 1; i >= 0; i-- {
		if x := c.Runs[i]; x.Branch == branch {
			d.Runs = append(d.Runs, prRun{N: x.N, Status: x.Status, WallMS: x.WallMS, Start: x.Start})
		}
	}
	m := &d.Metrics
	m.WallMS, m.Tests = run.WallMS, len(run.Tests)
	m.Failures, m.Retries = countOutcomes(run)
	now := testSet(run)
	var before map[string]string
	base, med, hasBase := baseOf(c, def, run)
	if hasBase {
		d.Base = &base
		m.BaseWallMS, m.MedianMS, m.BaseTests = base.WallMS, med, len(base.Tests)
		m.BaseFailures, m.BaseRetries = countOutcomes(base)
		before = testSet(base)
	}
	d.Accounting.Added, d.Accounting.Removed, d.Accounting.Same = []string{}, []string{}, 0
	if hasBase {
		d.Accounting.Added, _ = diffNames(now, before)
		d.Accounting.Removed, d.Accounting.Same = diffNames(before, now)
	}
	if d.Accounting.Added == nil {
		d.Accounting.Added = []string{}
	}
	if d.Accounting.Removed == nil {
		d.Accounting.Removed = []string{}
	}
	baseMS, nowMS := map[string]int64{}, map[string]int64{}
	if hasBase {
		for _, t := range base.Tests {
			baseMS[t.Name] = t.MS
		}
	}
	for _, t := range run.Tests {
		nowMS[t.Name] = t.MS
	}
	names := map[string]bool{}
	for n := range now {
		names[n] = true
	}
	for n := range before {
		names[n] = true
	}
	var all []testChange
	for n := range names {
		ch := changeOf(before[n], now[n], baseMS[n], nowMS[n])
		if hasBase && ch != "Unchanged" && ch != "Slower" && ch != "Faster" || !hasBase && now[n] == "fail" {
			all = append(all, testChange{Name: n, Change: ch, BaseState: before[n], State: now[n], BaseMS: baseMS[n], MS: nowMS[n]})
		}
		if ch == "Newly failing" || (before[n] == "" && now[n] == "fail") {
			m.NewFailures++
		}
	}
	rank := map[string]int{"Newly failing": 0, "Outcome changed": 1, "Fixed": 2, "New": 3, "Removed": 4}
	slices.SortFunc(all, func(x, y testChange) int {
		return cmp.Or(cmp.Compare(rank[x.Change], rank[y.Change]), strings.Compare(x.Name, y.Name))
	})
	if len(all) > maxChanges {
		d.MoreChanges = len(all) - maxChanges
		all = all[:maxChanges]
	}
	if all != nil {
		d.Changes = all
	}
	d.Verdict = "passed"
	if run.Status != "passed" || m.NewFailures > 0 {
		d.Verdict = "failed"
	}
	d.Check = checkText(d, run)
	return d, nil
}

func checkText(d prDoc, run Run) string {
	m := d.Metrics
	var b strings.Builder
	fmt.Fprintf(&b, "vtc · %s · run %s · %s\n", d.Branch, hashRun(run.N), strings.ToUpper(d.Verdict))
	fmt.Fprintf(&b, "%d new %s · %s", m.NewFailures, plural(m.NewFailures, "failure", "failures"), dur(m.WallMS))
	if d.Base != nil {
		fmt.Fprintf(&b, " vs %s on %s (median of runs, latest %s)", dur(m.MedianMS), d.DefaultBranch, dur(m.BaseWallMS))
	}
	b.WriteString("\n")
	if d.Base != nil {
		fmt.Fprintf(&b, "Tests: %d added, %d removed, %d same names, against run %s.\n", len(d.Accounting.Added), len(d.Accounting.Removed), d.Accounting.Same, hashRun(d.Base.N))
	} else {
		fmt.Fprintf(&b, "No run on %s to compare with.\n", d.DefaultBranch)
	}
	fmt.Fprintf(&b, "%d %s retried.", m.Retries, plural(m.Retries, "retry", "retries"))
	return b.String()
}
