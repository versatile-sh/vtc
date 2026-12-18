package ui

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/insight"
)

const diagConfirmRuns = 5

type diagUnit struct {
	Name    string `json:"name"`
	Package string `json:"package"`
	Test    string `json:"test"`
	MS      int64  `json:"ms"`
	Step    string `json:"step"`
}

type diagBar struct {
	Index   int    `json:"index"`
	Step    string `json:"step"`
	WallMS  int64  `json:"wall_ms"`
	Whole   bool   `json:"whole"`
	Current bool   `json:"current"`
}

type diagLimit struct {
	WorkMS        int64     `json:"work_ms"`
	Shards        int       `json:"shards"`
	MeanMS        int64     `json:"mean_ms"`
	LongestMS     int64     `json:"longest_ms"`
	LongestUnit   string    `json:"longest_unit"`
	BoundMS       int64     `json:"bound_ms"`
	SplitMS       int64     `json:"split_ms"`
	NextUnit      string    `json:"next_unit"`
	NextMS        int64     `json:"next_ms"`
	UnitMS        int64     `json:"unit_ms"`
	Bars          []diagBar `json:"bars"`
	CannotMoveOut bool      `json:"cannot_move"`
}

type diagWhole struct {
	Known     bool  `json:"known"`
	IsTest    bool  `json:"is_test"`
	Subtests  int   `json:"subtests"`
	ElapsedMS int64 `json:"elapsed_ms"`
}

type diagConfirm struct {
	Finding    int       `json:"finding"`
	Branch     string    `json:"branch,omitempty"`
	BaselineMS int64     `json:"baseline_ms"`
	At         time.Time `json:"at"`
	Faster     int       `json:"faster"`
	Seen       int       `json:"seen"`
	Of         int       `json:"of"`
	Runs       []int     `json:"runs"`
}

type diagnoseDoc struct {
	Run       Run          `json:"run"`
	Shard     Shard        `json:"shard"`
	Title     string       `json:"title"`
	Unit      diagUnit     `json:"unit"`
	Finding   *Finding     `json:"finding"`
	Prompt    *Prompt      `json:"prompt"`
	Limit     diagLimit    `json:"limit"`
	Whole     diagWhole    `json:"whole"`
	Confirm   *diagConfirm `json:"confirm"`
	DefaultBr string       `json:"default_branch"`
}

func diagUnits(run Run) []diagUnit {
	var out []diagUnit
	hasTests := map[string]bool{}
	for _, t := range run.Tests {
		hasTests[t.Package] = true
		_, test := splitTest(t.Name)
		out = append(out, diagUnit{Name: t.Name, Package: t.Package, Test: test, MS: t.MS, Step: t.Step})
	}
	for _, p := range run.Packages {
		if !hasTests[p.Name] {
			out = append(out, diagUnit{Name: p.Name, Package: p.Name, MS: p.MS, Step: p.Step})
		}
	}
	slices.SortStableFunc(out, func(a, b diagUnit) int { return cmp.Compare(b.MS, a.MS) })
	return out
}

func (a *App) diagnose(c *Corpus, r *http.Request) (any, error) {
	run, ok := c.Get(r.PathValue("ref"))
	if !ok {
		return nil, errNotFound
	}
	var sh Shard
	found := false
	for _, s := range run.Shards {
		if s.Step == r.PathValue("step") {
			sh, found = s, true
		}
	}
	if !found {
		return nil, errNotFound
	}
	doc := diagnoseDoc{Run: run, Shard: sh, DefaultBr: a.src.Project.DefaultBranch}
	units := diagUnits(run)
	subject := diagUnit{Name: sh.TopUnit, MS: sh.TopMS}
	for _, u := range units {
		if u.Name == sh.TopUnit && u.Step == sh.Step {
			subject = u
			break
		}
	}
	if subject.Package == "" {
		subject.Package, subject.Test = splitTest(subject.Name)
	}
	doc.Unit = subject
	doc.Limit = diagLimitOf(run, sh, subject, units)
	doc.Whole = a.diagWholeOf(run, sh, subject)
	all, err := a.findingsOf(c)
	if err != nil {
		return nil, err
	}
	if f, ok := diagMatch(all, sh, subject); ok {
		doc.Finding = &f
		p := PromptFor(f, c, a.src.Project)
		doc.Prompt = &p
		doc.Confirm = a.diagConfirmOf(c, f)
	}
	doc.Title = diagnoseTitle(sh, subject, doc.Finding)
	return doc, nil
}

func diagLimitOf(run Run, sh Shard, subject diagUnit, units []diagUnit) diagLimit {
	l := diagLimit{Shards: len(run.Shards), UnitMS: subject.MS, Bars: []diagBar{}}
	for _, s := range run.Shards {
		l.WorkMS += s.WallMS
		l.Bars = append(l.Bars, diagBar{Index: s.Index, Step: s.Step, WallMS: s.WallMS, Whole: s.Whole, Current: s.Step == sh.Step})
	}
	if l.Shards > 0 {
		l.MeanMS = l.WorkMS / int64(l.Shards)
	}
	if len(units) > 0 {
		l.LongestMS, l.LongestUnit = units[0].MS, units[0].Name
	}
	l.LongestMS = max(l.LongestMS, subject.MS)
	if subject.MS >= l.LongestMS {
		l.LongestUnit = subject.Name
	}
	for _, u := range units {
		if u.Name != subject.Name {
			l.NextUnit, l.NextMS = u.Name, u.MS
			break
		}
	}
	l.BoundMS = max(l.LongestMS, l.MeanMS)
	l.SplitMS = max(l.NextMS, l.MeanMS)
	l.CannotMoveOut = subject.MS > 0 && subject.MS >= l.MeanMS
	return l
}

func (a *App) diagWholeOf(run Run, sh Shard, subject diagUnit) diagWhole {
	w := diagWhole{IsTest: subject.Test != ""}
	if !w.IsTest {
		return w
	}
	d, err := Step(a.src.Root, sh.Record, stepOfRecord(run, sh))
	if err != nil {
		return w
	}
	for _, t := range d.Tests {
		if t.Package == subject.Package && t.Name == subject.Test {
			w.Known, w.Subtests, w.ElapsedMS = true, t.Subtests, t.ElapsedMS
			break
		}
	}
	return w
}

func diagMatch(all []Finding, sh Shard, subject diagUnit) (Finding, bool) {
	for _, kind := range []string{insight.KindDominantTest, insight.KindShardImbalance, insight.KindSlowTests} {
		for _, f := range all {
			if f.Kind != kind {
				continue
			}
			switch kind {
			case insight.KindShardImbalance:
				if f.Subject == sh.Step {
					return f, true
				}
			default:
				for _, s := range strings.Split(f.Subject, ", ") {
					if subject.Name != "" && s == subject.Name {
						return f, true
					}
				}
			}
		}
	}
	return Finding{}, false
}

func (a *App) diagConfirmOf(c *Corpus, f Finding) *diagConfirm {
	hs, err := Handoffs(a.src.State)
	if err != nil {
		return nil
	}
	for _, h := range hs {
		if h.Key != f.Key {
			continue
		}
		d := &diagConfirm{Finding: f.N, Branch: h.Branch, BaselineMS: h.BaselineMS, At: h.At, Of: diagConfirmRuns, Runs: []int{}}
		for _, r := range c.Runs {
			if r.Branch != a.src.Project.DefaultBranch || !r.Start.After(h.At) || len(d.Runs) >= diagConfirmRuns {
				continue
			}
			d.Runs = append(d.Runs, r.N)
			d.Seen++
			if r.WallMS < h.BaselineMS {
				d.Faster++
			}
		}
		return d
	}
	return nil
}

func diagnoseTitle(sh Shard, subject diagUnit, f *Finding) string {
	switch {
	case f != nil:
		return f.Title
	case subject.Name != "":
		return short(subject.Name) + " sets the pace of " + sh.Step
	}
	return "Shard " + sh.Step + " has no dominant unit"
}
