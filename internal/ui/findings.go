package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/insight"
)

// The finding kinds the app adds to the insight detectors: a test that failed, and one that timed out.
const (
	KindTestFailure = "test-failure"
	KindTestTimeout = "test-timeout"
)

// Window is how far back the findings look.
const Window = 30 * 24 * time.Hour

// The states a finding is in.
const (
	StateOpen    = "open"
	StateFixed   = "fixed"
	StateIgnored = "ignored"
)

// Finding is one problem the runs show, numbered once and for good: what it is, where it was seen and its state.
type Finding struct {
	N        int       `json:"n"`
	Key      string    `json:"key"`
	Kind     string    `json:"kind"`
	Title    string    `json:"title"`
	Subject  string    `json:"subject"`
	Detail   string    `json:"detail"`
	Fix      string    `json:"fix"`
	ImpactMS int64     `json:"impact_ms"`
	Impact   string    `json:"impact"`
	State    string    `json:"state"`
	Opened   time.Time `json:"opened"`
	Runs     []int     `json:"runs"`
	First    int       `json:"first_run"`
	Last     int       `json:"last_run"`
	Commit   string    `json:"commit"`
	Branch   string    `json:"branch,omitempty"`
	Scope    string    `json:"scope"`
	Shard    string    `json:"shard,omitempty"`
}

type seen struct {
	f     Finding
	runs  []int
	scope string
}

func scopeOf(r Run) string {
	return r.Gate + "|" + r.Task + "|" + r.Kind
}

// Basis returns the runs findings come from: those of the default branch inside the window, or every run in the window
// when the default branch has none.
func Basis(c *Corpus, p Project, now time.Time) []Run {
	var all, main []Run
	for _, r := range c.Runs {
		if now.Sub(r.Start) > Window {
			continue
		}
		all = append(all, r)
		if r.Branch == p.DefaultBranch {
			main = append(main, r)
		}
	}
	if len(main) > 0 {
		return main
	}
	return all
}

// Findings numbers and returns every finding of the basis runs, open first and by time at stake, with the state the
// ledger of state and the latest run of each scope give it; a failed test that vtc flaky names is a flaky finding.
func Findings(c *Corpus, p Project, state string, now time.Time, flaky []FlakyTest) ([]Finding, error) {
	basis := Basis(c, p, now)
	isFlaky := map[string]FlakyTest{}
	for _, f := range flaky {
		isFlaky[f.Name] = f
	}
	latest := map[string]int{}
	for _, r := range basis {
		latest[scopeOf(r)] = r.N
	}
	byKey := map[string]*seen{}
	var order []string
	add := func(r Run, f Finding) {
		f.Key = f.Kind + "\x00" + f.Subject
		s, ok := byKey[f.Key]
		if !ok {
			s = &seen{f: f, scope: scopeOf(r)}
			byKey[f.Key] = s
			order = append(order, f.Key)
		}
		if len(s.runs) == 0 || s.runs[len(s.runs)-1] != r.N {
			s.runs = append(s.runs, r.N)
		}
		s.f.ImpactMS, s.f.Detail, s.f.Commit, s.f.Branch, s.f.Shard = f.ImpactMS, f.Detail, r.Commit, r.Branch, f.Shard
		s.scope = scopeOf(r)
	}
	for _, r := range basis {
		for _, h := range r.Hints {
			add(r, Finding{Kind: h.Kind, Subject: h.Subject, ImpactMS: h.ImpactMS, Detail: h.Detail})
		}
		for _, sh := range r.Shards {
			for _, name := range sh.Failed {
				if fl, ok := isFlaky[name]; ok {
					add(r, Finding{Kind: insight.KindFlaky, Subject: name, ImpactMS: sh.WallMS, Shard: sh.Step,
						Detail: fmt.Sprintf("%s failed %d of %d runs of one tree (%s)", name, fl.Failed, fl.Runs, fl.Source)})
					continue
				}
				ms := int64(0)
				for _, t := range r.Tests {
					if t.Name == name {
						ms = t.MS
					}
				}
				add(r, Finding{Kind: KindTestFailure, Subject: name, ImpactMS: sh.WallMS, Detail: fmt.Sprintf("%s failed on %s after %s", name, sh.Step, dur(ms)), Shard: sh.Step})
			}
		}
		for _, fl := range r.Flaky {
			add(r, Finding{Kind: insight.KindFlaky, Subject: fl.Name, Detail: fmt.Sprintf("%s failed %d and passed %d times when rerun alone (%s)", fl.Name, fl.Failed, fl.Passed, fl.Label)})
		}
	}
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	led, err := loadFindingLedger(state)
	if err != nil {
		return nil, err
	}
	changed := false
	out := make([]Finding, 0, len(order))
	for _, key := range order {
		s := byKey[key]
		f := s.f
		st, ok := led.Findings[key]
		if !ok {
			led.Next++
			st = FindingState{N: led.Next, Opened: now.UTC()}
			led.Findings[key] = st
			changed = true
		}
		f.N, f.Opened, f.Runs, f.Scope = st.N, st.Opened, s.runs, s.scope
		f.First, f.Last = s.runs[0], s.runs[len(s.runs)-1]
		f.Fix = fixFor(f.Kind)
		f.Title, f.Impact = title(f), impact(f)
		switch {
		case st.Ignored:
			f.State = StateIgnored
		case latest[s.scope] == f.Last:
			f.State = StateOpen
		default:
			f.State = StateFixed
		}
		out = append(out, f)
	}
	if changed {
		if err := saveFindingLedger(state, led); err != nil {
			return nil, err
		}
	}
	rank := map[string]int{StateOpen: 0, StateFixed: 1, StateIgnored: 2}
	slices.SortStableFunc(out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(rank[a.State], rank[b.State]), cmp.Compare(b.ImpactMS, a.ImpactMS), cmp.Compare(a.N, b.N))
	})
	return out, nil
}

func fixFor(kind string) string {
	switch kind {
	case KindTestFailure:
		return "a test failed: find the cause in its output and fix the code or the test"
	case KindTestTimeout:
		return "a test ran past its deadline: find the wait or the work that grew and cut it"
	}
	return insight.FixFor(kind)
}

func splitTest(subject string) (pkg, test string) {
	for _, prefix := range []string{".Test", ".Fuzz", ".Example", ".Benchmark"} {
		if i := strings.Index(subject, prefix); i > 0 {
			return subject[:i], subject[i+1:]
		}
	}
	return subject, ""
}

func short(subject string) string {
	if pkg, test := splitTest(subject); test != "" {
		return test
	} else if i := strings.LastIndex(pkg, "/"); i >= 0 {
		return pkg[i+1:]
	}
	return subject
}

func title(f Finding) string {
	first, _, _ := strings.Cut(f.Subject, ", ")
	switch f.Kind {
	case insight.KindDominantTest:
		return "Split " + short(first)
	case insight.KindSlowTests:
		return "Slow tests led by " + short(first)
	case insight.KindSetupHeavy:
		return "Setup time in " + short(first)
	case insight.KindSerialPackage:
		return "Serial tests in " + short(first)
	case insight.KindWaitBound:
		return "Waiting in " + first
	case insight.KindShardImbalance:
		return "One unit fills " + first
	case insight.KindRegression:
		return short(first) + " got slower"
	case insight.KindFlaky:
		return "Flaky " + short(first)
	case KindTestFailure:
		return short(first) + " fails"
	case KindTestTimeout:
		return short(first) + " times out"
	}
	return f.Kind + " in " + short(first)
}

func impact(f Finding) string {
	switch f.Kind {
	case insight.KindFlaky:
		return fmt.Sprintf("seen in %d of the last runs", len(f.Runs))
	case KindTestFailure, KindTestTimeout:
		return fmt.Sprintf("failed in %d %s", len(f.Runs), plural(len(f.Runs), "run", "runs"))
	}
	return dur(f.ImpactMS) + " at stake per run"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func dur(ms int64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%d ms", ms)
	case ms < 60_000:
		return fmt.Sprintf("%.1f s", float64(ms)/1000)
	default:
		return fmt.Sprintf("%.1f min", float64(ms)/60_000)
	}
}
