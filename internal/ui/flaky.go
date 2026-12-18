package ui

import (
	"cmp"
	"net/http"
	"slices"
	"time"

	"github.com/versatile-sh/vtc/internal/insight"
)

const newWindow = 7 * 24 * time.Hour

type flakyCommit struct {
	Commit  string `json:"commit"`
	Failed  []int  `json:"failed"`
	Retried []int  `json:"retried"`
	Passed  []int  `json:"passed"`
}

type flakyItem struct {
	Name        string        `json:"name"`
	Package     string        `json:"package"`
	Test        string        `json:"test"`
	Failed      int           `json:"failed"`
	Runs        int           `json:"runs"`
	Source      string        `json:"source"`
	Label       string        `json:"label"`
	Last        time.Time     `json:"last"`
	Seen        int           `json:"seen"`
	FailedRuns  []int         `json:"failed_runs"`
	RetriedRuns []int         `json:"retried_runs"`
	FirstRun    int           `json:"first_run"`
	FirstSeen   time.Time     `json:"first_seen"`
	Retries     int           `json:"retries"`
	RetryPassed int           `json:"retry_passed"`
	RetryFailed int           `json:"retry_failed"`
	RetryMS     int64         `json:"retry_ms"`
	SameCommit  []flakyCommit `json:"same_commit"`
	Finding     int           `json:"finding"`
	Prompt      *Prompt       `json:"prompt"`
}

type flakyDoc struct {
	Count   int         `json:"count"`
	New7d   int         `json:"new_7d"`
	Items   []flakyItem `json:"items"`
	Project string      `json:"project"`
}

func (a *App) flaky(c *Corpus, _ *http.Request) (any, error) {
	idx := indexTests(c)
	list := a.FlakyTests()
	fs, _ := a.findingsOf(c)
	doc := flakyDoc{Items: []flakyItem{}, Project: a.src.Project.Name}
	now := a.now()
	slices.SortStableFunc(list, func(x, y FlakyTest) int { return cmp.Compare(y.Failed, x.Failed) })
	for _, f := range list {
		pkg, test := splitTest(f.Name)
		it := flakyItem{Name: f.Name, Package: pkg, Test: cmp.Or(test, f.Name), Failed: f.Failed, Runs: f.Runs, Source: f.Source, Label: f.Label, Last: f.Last,
			FailedRuns: []int{}, RetriedRuns: []int{}, SameCommit: []flakyCommit{}}
		byCommit := map[string]*flakyCommit{}
		var commits []string
		for _, o := range idx[f.Name] {
			run := c.Runs[o.run]
			it.Seen++
			cm, ok := byCommit[run.Commit]
			if !ok {
				cm = &flakyCommit{Commit: run.Commit, Failed: []int{}, Retried: []int{}, Passed: []int{}}
				byCommit[run.Commit] = cm
				commits = append(commits, run.Commit)
			}
			if o.outcome == outcomePass {
				cm.Passed = append(cm.Passed, run.N)
				continue
			}
			if it.FirstRun == 0 {
				it.FirstRun, it.FirstSeen = run.N, run.Start
			}
			it.Retries += o.unit.Retries
			it.RetryMS += o.unit.MS
			if o.outcome == outcomeFail {
				it.FailedRuns = append(it.FailedRuns, run.N)
				cm.Failed = append(cm.Failed, run.N)
			} else {
				it.RetriedRuns = append(it.RetriedRuns, run.N)
				cm.Retried = append(cm.Retried, run.N)
			}
		}
		for _, k := range commits {
			if cm := byCommit[k]; len(cm.Failed) > 0 && len(cm.Passed)+len(cm.Retried) > 0 || len(cm.Retried) > 0 && len(cm.Passed) > 0 {
				it.SameCommit = append(it.SameCommit, *cm)
			}
		}
		for _, r := range c.Runs {
			for _, fl := range r.Flaky {
				if fl.Name == f.Name {
					it.RetryPassed += fl.Passed
					it.RetryFailed += fl.Failed
				}
			}
		}
		if fi := findingOfFlaky(fs, f.Name); fi != nil {
			p := PromptFor(*fi, c, a.src.Project)
			it.Finding, it.Prompt = fi.N, &p
		}
		if !it.FirstSeen.IsZero() && now.Sub(it.FirstSeen) <= newWindow {
			doc.New7d++
		}
		doc.Items = append(doc.Items, it)
	}
	doc.Count = len(doc.Items)
	return doc, nil
}

func findingOfFlaky(fs []Finding, name string) *Finding {
	var best *Finding
	for i, f := range fs {
		if f.Kind != insight.KindFlaky || f.Subject != name {
			continue
		}
		if best == nil || f.State == StateOpen && best.State != StateOpen {
			best = &fs[i]
		}
	}
	return best
}
