// Package insight turns finished runs into the facts an agent needs to make a test suite faster: where the time
// goes, what drifted from its history, and findings that name the evidence and the class of fix.
package insight

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/timing"
)

// Schema is the version of the report this package writes.
const Schema = 1

// DefaultTop is how many packages and tests a report lists when Options.Top is zero.
const DefaultTop = 10

const goSplitter = "gotest"

// Run is one finished run and the unit results of its steps, keyed by step id.
type Run struct {
	Report  schema.Report
	Results map[string]port.ShardResults
}

// Flaky is one test that both failed and passed, as the flaky view records it.
type Flaky struct {
	Name   string `json:"name"`
	Failed int    `json:"failed"`
	Runs   int    `json:"runs"`
	Source string `json:"source"`
}

// Options bounds a report: Top packages and tests are listed.
type Options struct {
	Top int
}

// Report is the versioned analysis of one run against its history.
type Report struct {
	Schema      int              `json:"schema"`
	Run         RunSummary       `json:"run"`
	History     int              `json:"history_runs"`
	Packages    []Package        `json:"packages"`
	Tests       []Test           `json:"tests"`
	Shards      []Balance        `json:"shards"`
	Cache       Cache            `json:"cache"`
	Flaky       []Flaky          `json:"flaky"`
	Regressions []Regression     `json:"regressions"`
	Findings    []Finding        `json:"findings"`
	Profiles    []PackageProfile `json:"profiles"`
}

// RunSummary is the run analysed: its totals and its steps, slowest first.
type RunSummary struct {
	Name       string    `json:"name"`
	Gate       string    `json:"gate"`
	Status     string    `json:"status"`
	Start      time.Time `json:"start"`
	WallMS     int64     `json:"wall_ms"`
	CPUMS      int64     `json:"cpu_ms"`
	PeakRSSKiB int64     `json:"peak_rss_kib"`
	TestMS     int64     `json:"test_ms"`
	Steps      []Step    `json:"steps"`
}

// Step is one step or shard of the run; Share is its part of the run wall time.
type Step struct {
	ID         string  `json:"id"`
	SplitOf    string  `json:"split_of,omitempty"`
	Status     string  `json:"status"`
	WallMS     int64   `json:"wall_ms"`
	CPUMS      int64   `json:"cpu_ms"`
	PeakRSSKiB int64   `json:"peak_rss_kib"`
	Share      float64 `json:"share"`
}

// Package is one Go package: its time, the time of its top-level tests, the rest as setup, and its share of TestMS.
type Package struct {
	Name    string  `json:"name"`
	Step    string  `json:"step"`
	MS      int64   `json:"ms"`
	Tests   int     `json:"tests"`
	TestMS  int64   `json:"test_ms"`
	SetupMS int64   `json:"setup_ms"`
	Share   float64 `json:"share"`
}

// Test is one top-level test or spec, its share of TestMS and its recorded times in earlier runs, oldest first.
type Test struct {
	Name    string  `json:"name"`
	Package string  `json:"package,omitempty"`
	Step    string  `json:"step"`
	MS      int64   `json:"ms"`
	Share   float64 `json:"share"`
	History []int64 `json:"history_ms,omitempty"`
}

// Balance is how evenly the shards of one split step finished.
type Balance struct {
	Step      string  `json:"step"`
	Shards    int     `json:"shards"`
	MaxMS     int64   `json:"max_ms"`
	MeanMS    int64   `json:"mean_ms"`
	Imbalance float64 `json:"imbalance"`
	Slowest   string  `json:"slowest"`
	TopUnit   string  `json:"top_unit,omitempty"`
	TopUnitMS int64   `json:"top_unit_ms,omitempty"`
}

// Cache counts the Go packages whose result was replayed from the go test cache.
type Cache struct {
	Packages int     `json:"packages"`
	Cached   int     `json:"cached"`
	HitRate  float64 `json:"hit_rate"`
}

// Regression is a test slower than its history: P75MS and Spread are those of its earlier passing samples.
type Regression struct {
	Name    string  `json:"name"`
	MS      int64   `json:"ms"`
	P75MS   int64   `json:"p75_ms"`
	Spread  float64 `json:"spread"`
	Samples int     `json:"samples"`
}

// Analyze reports cur against past, oldest first, and the flaky tests already found.
func Analyze(cur Run, past []Run, flaky []Flaky, opt Options) Report {
	top := cmp.Or(opt.Top, DefaultTop)
	units := collect(cur)
	r := Report{Schema: Schema, Run: summary(cur.Report), History: len(past), Flaky: slices.Clone(flaky)}
	for _, p := range units.packages {
		r.Run.TestMS += p.MS
	}
	if r.Run.TestMS == 0 {
		for _, t := range units.tests {
			r.Run.TestMS += t.MS
		}
	}
	for i := range units.packages {
		units.packages[i].Share = share(units.packages[i].MS, r.Run.TestMS)
	}
	for i := range units.tests {
		units.tests[i].Share = share(units.tests[i].MS, r.Run.TestMS)
	}
	r.Cache = units.cache
	r.Shards = balances(cur)
	series := history(past)
	r.Regressions = regressions(units.tests, series)
	r.Findings = findings(r, units)
	r.Packages = units.packages[:min(top, len(units.packages))]
	r.Tests = units.tests[:min(top, len(units.tests))]
	for i := range r.Tests {
		if s := series[r.Tests[i].Name]; len(s) > 0 {
			r.Tests[i].History = msOf(s)
		}
	}
	r.Flaky = r.Flaky[:min(top, len(r.Flaky))]
	r.Regressions = r.Regressions[:min(top, len(r.Regressions))]
	if r.Flaky == nil {
		r.Flaky = []Flaky{}
	}
	r.Profiles = []PackageProfile{}
	return r
}

func summary(rep schema.Report) RunSummary {
	s := RunSummary{Name: rep.Name, Gate: rep.Gate, Status: string(rep.Status), Start: rep.Start, WallMS: rep.WallMS, Steps: []Step{}}
	for _, st := range rep.Steps {
		if st.Status == schema.StatusUnaffected {
			continue
		}
		cpu := st.UserCPUMS + st.SystemCPUMS
		s.CPUMS += cpu
		s.PeakRSSKiB = max(s.PeakRSSKiB, st.PeakRSSKiB)
		s.Steps = append(s.Steps, Step{ID: st.ID, SplitOf: st.SplitOf, Status: string(st.Status), WallMS: st.WallMS, CPUMS: cpu, PeakRSSKiB: st.PeakRSSKiB, Share: share(st.WallMS, rep.WallMS)})
	}
	slices.SortStableFunc(s.Steps, func(a, b Step) int { return cmp.Or(cmp.Compare(b.WallMS, a.WallMS), strings.Compare(a.ID, b.ID)) })
	return s
}

type unitSet struct {
	packages []Package
	tests    []Test
	byPkg    map[string][]Test
	cache    Cache
}

func collect(run Run) unitSet {
	u := unitSet{packages: []Package{}, tests: []Test{}, byPkg: map[string][]Test{}}
	for _, st := range run.Report.Steps {
		got, ok := run.Results[st.ID]
		if !ok {
			continue
		}
		for _, p := range got.Packages {
			u.cache.Packages++
			if p.Cached {
				u.cache.Cached++
			}
		}
		pkgs, own := map[string]int{}, map[string][]Test{}
		for key, d := range got.Times {
			if st.Splitter != goSplitter {
				u.tests = append(u.tests, Test{Name: key, Step: st.ID, MS: d.Milliseconds()})
				continue
			}
			pkg, test, isTest := strings.Cut(key, " ")
			if !isTest {
				pkgs[pkg] = len(u.packages)
				u.packages = append(u.packages, Package{Name: pkg, Step: st.ID, MS: d.Milliseconds()})
				continue
			}
			t := Test{Name: pkg + "." + test, Package: pkg, Step: st.ID, MS: d.Milliseconds()}
			u.tests = append(u.tests, t)
			u.byPkg[pkg] = append(u.byPkg[pkg], t)
			own[pkg] = append(own[pkg], t)
		}
		for pkg, i := range pkgs {
			for _, t := range own[pkg] {
				u.packages[i].Tests++
				u.packages[i].TestMS += t.MS
			}
			u.packages[i].SetupMS = max(0, u.packages[i].MS-u.packages[i].TestMS)
		}
	}
	if u.cache.Packages > 0 {
		u.cache.HitRate = round(float64(u.cache.Cached) / float64(u.cache.Packages))
	}
	slices.SortFunc(u.packages, func(a, b Package) int { return cmp.Or(cmp.Compare(b.MS, a.MS), strings.Compare(a.Name, b.Name)) })
	slices.SortFunc(u.tests, func(a, b Test) int { return cmp.Or(cmp.Compare(b.MS, a.MS), strings.Compare(a.Name, b.Name)) })
	for pkg := range u.byPkg {
		slices.SortFunc(u.byPkg[pkg], func(a, b Test) int { return cmp.Or(cmp.Compare(b.MS, a.MS), strings.Compare(a.Name, b.Name)) })
	}
	return u
}

func balances(run Run) []Balance {
	groups := map[string][]schema.StepRun{}
	for _, st := range run.Report.Steps {
		if st.SplitOf != "" && st.Status != schema.StatusUnaffected {
			groups[st.SplitOf] = append(groups[st.SplitOf], st)
		}
	}
	out := []Balance{}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		shards := groups[id]
		if len(shards) < 2 {
			continue
		}
		b := Balance{Step: id, Shards: len(shards)}
		var sum int64
		for _, s := range shards {
			sum += s.WallMS
			if s.WallMS > b.MaxMS || b.Slowest == "" {
				b.MaxMS, b.Slowest = s.WallMS, s.ID
			}
		}
		b.MeanMS = sum / int64(len(shards))
		if b.MeanMS > 0 {
			b.Imbalance = round(float64(b.MaxMS) / float64(b.MeanMS))
		}
		for key, d := range run.Results[b.Slowest].Times {
			if strings.Contains(key, " ") && run.Results[b.Slowest].Times[strings.SplitN(key, " ", 2)[0]] > 0 {
				continue
			}
			if ms := d.Milliseconds(); ms > b.TopUnitMS || (ms == b.TopUnitMS && key < b.TopUnit) {
				b.TopUnit, b.TopUnitMS = key, ms
			}
		}
		out = append(out, b)
	}
	return out
}

type sample struct {
	ms   int64
	pass bool
}

func history(past []Run) map[string][]sample {
	out := map[string][]sample{}
	for _, run := range past {
		for _, st := range run.Report.Steps {
			got, ok := run.Results[st.ID]
			if !ok {
				continue
			}
			failed := map[string]bool{}
			for _, t := range got.Tests {
				if t.Result == "fail" {
					failed[t.Name] = true
				}
			}
			for key, d := range got.Times {
				name := key
				if st.Splitter == goSplitter {
					pkg, test, isTest := strings.Cut(key, " ")
					if !isTest {
						continue
					}
					name = pkg + "." + test
				}
				out[name] = append(out[name], sample{ms: d.Milliseconds(), pass: !failed[name]})
			}
		}
	}
	return out
}

func msOf(s []sample) []int64 {
	out := make([]int64, len(s))
	for i, x := range s {
		out[i] = x.ms
	}
	return out
}

func regressions(tests []Test, series map[string][]sample) []Regression {
	out := []Regression{}
	for _, t := range tests {
		s := series[t.Name]
		if len(s) < minSamples {
			continue
		}
		f := timing.File{Schema: timing.Schema, Keep: len(s), Units: map[string]timing.Unit{t.Name: {Samples: make([]timing.Sample, len(s))}}}
		for i, x := range s {
			f.Units[t.Name].Samples[i] = timing.Sample{Milliseconds: x.ms, Pass: x.pass}
		}
		p75, _ := f.Estimate(t.Name)
		spread, _ := f.Spread(t.Name)
		if math.IsInf(spread, 0) || math.IsNaN(spread) {
			spread = 0
		}
		base := p75.Milliseconds()
		if t.MS-base < regressionFloorMS || float64(t.MS) < float64(base)*(1+max(spread, regressionRatio)) {
			continue
		}
		out = append(out, Regression{Name: t.Name, MS: t.MS, P75MS: base, Spread: round(spread), Samples: len(s)})
	}
	slices.SortFunc(out, func(a, b Regression) int {
		return cmp.Or(cmp.Compare(b.MS-b.P75MS, a.MS-a.P75MS), strings.Compare(a.Name, b.Name))
	})
	return out
}

func share(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return round(float64(part) / float64(whole))
}

func round(x float64) float64 {
	return math.Round(x*1000) / 1000
}
