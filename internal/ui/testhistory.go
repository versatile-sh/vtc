package ui

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/insight"
	"github.com/versatile-sh/vtc/internal/runrec"
)

const (
	timelineRuns  = 40
	maxPicks      = 300
	maxFailureIO  = 30
	outcomePass   = "pass"
	outcomeRetry  = "retried"
	outcomeFail   = "fail"
	outcomeAbsent = "absent"
)

type testOcc struct {
	run     int
	unit    runrec.Unit
	outcome string
}

type testMark struct {
	Run     int       `json:"run"`
	Outcome string    `json:"outcome"`
	MS      int64     `json:"ms"`
	Retries int       `json:"retries"`
	Commit  string    `json:"commit"`
	Branch  string    `json:"branch,omitempty"`
	Start   time.Time `json:"start"`
}

type testPick struct {
	Name     string    `json:"name"`
	Package  string    `json:"package"`
	Test     string    `json:"test"`
	Runs     int       `json:"runs"`
	Failed   int       `json:"failed"`
	Retried  int       `json:"retried"`
	MedianMS int64     `json:"median_ms"`
	LastMS   int64     `json:"last_ms"`
	State    string    `json:"state"`
	Last     time.Time `json:"last"`
}

type testMetrics struct {
	Runs           int   `json:"runs"`
	Failed         int   `json:"failed"`
	Recovered      int   `json:"recovered"`
	Retries        int   `json:"retries"`
	MedianMS       int64 `json:"median_ms"`
	LastMS         int64 `json:"last_ms"`
	LastRun        int   `json:"last_run"`
	CancelledEarly int   `json:"cancelled_early"`
}

type testSignature struct {
	Signature string    `json:"signature"`
	Count     int       `json:"count"`
	Runs      []int     `json:"runs"`
	FirstRun  int       `json:"first_run"`
	First     time.Time `json:"first"`
	Branch    string    `json:"branch,omitempty"`
}

type testFailure struct {
	Run       int       `json:"run"`
	Commit    string    `json:"commit"`
	Branch    string    `json:"branch,omitempty"`
	Step      string    `json:"step"`
	Start     time.Time `json:"start"`
	Signature string    `json:"signature"`
	Timeout   bool      `json:"timeout"`
	Excerpt   []string  `json:"excerpt"`
}

type testRef struct {
	Run   int       `json:"run"`
	Start time.Time `json:"start"`
}

type testDoc struct {
	Name         string          `json:"name"`
	Package      string          `json:"package"`
	Test         string          `json:"test"`
	Language     string          `json:"language"`
	State        string          `json:"state"`
	Picks        []testPick      `json:"picks"`
	Finding      *Finding        `json:"finding"`
	Prompt       *Prompt         `json:"prompt"`
	FirstFailure *testRef        `json:"first_failure"`
	Metrics      testMetrics     `json:"metrics"`
	Timeline     []testMark      `json:"timeline"`
	Marker       int             `json:"marker"`
	Signatures   []testSignature `json:"signatures"`
	Failures     []testFailure   `json:"failures"`
	HostCPUs     []int           `json:"host_cpus"`
	Reproduce    string          `json:"reproduce"`
}

func outcomeOf(u runrec.Unit) string {
	switch {
	case u.Outcome == "fail":
		return outcomeFail
	case u.Outcome == "skip", u.Outcome == "":
		return ""
	case u.Retries > 0 || u.Flaky != "":
		return outcomeRetry
	}
	return outcomePass
}

var outcomeRank = map[string]int{outcomePass: 0, outcomeRetry: 1, outcomeFail: 2}

func indexTests(c *Corpus) map[string][]testOcc {
	idx := map[string][]testOcc{}
	for i, r := range c.Runs {
		at := map[string]int{}
		for _, u := range r.Tests {
			o := outcomeOf(u)
			if o == "" {
				continue
			}
			list := idx[u.Name]
			if j, ok := at[u.Name]; ok {
				if outcomeRank[o] > outcomeRank[list[j].outcome] {
					list[j] = testOcc{run: i, unit: u, outcome: o}
				}
				continue
			}
			at[u.Name] = len(list)
			idx[u.Name] = append(list, testOcc{run: i, unit: u, outcome: o})
		}
	}
	return idx
}

func testMedian(ms []int64) int64 {
	if len(ms) == 0 {
		return 0
	}
	s := slices.Clone(ms)
	slices.Sort(s)
	return s[len(s)/2]
}

func occStats(c *Corpus, occs []testOcc) testMetrics {
	var m testMetrics
	var ms []int64
	for _, o := range occs {
		m.Runs++
		ms = append(ms, o.unit.MS)
		switch o.outcome {
		case outcomeFail:
			m.Failed++
		case outcomeRetry:
			m.Recovered++
		}
		m.Retries += o.unit.Retries
	}
	m.MedianMS = testMedian(ms)
	if n := len(occs); n > 0 {
		m.LastMS, m.LastRun = occs[n-1].unit.MS, c.Runs[occs[n-1].run].N
	}
	return m
}

func stateOf(occs []testOcc, flaky bool) string {
	switch {
	case len(occs) > 0 && occs[len(occs)-1].outcome == outcomeFail:
		return "failing"
	case flaky || slices.ContainsFunc(occs, func(o testOcc) bool { return o.outcome == outcomeRetry }):
		return "flaky"
	}
	return "passing"
}

func (a *App) test(c *Corpus, r *http.Request) (any, error) {
	idx := indexTests(c)
	name := r.URL.Query().Get("name")
	doc := testDoc{Name: name, Language: "Go", Picks: []testPick{}, Timeline: []testMark{}, Signatures: []testSignature{}, Failures: []testFailure{}, HostCPUs: []int{}}
	flaky := map[string]bool{}
	for _, f := range a.FlakyTests() {
		flaky[f.Name] = true
	}
	if name == "" {
		for n, occs := range idx {
			m := occStats(c, occs)
			pkg, test := splitTest(n)
			doc.Picks = append(doc.Picks, testPick{Name: n, Package: pkg, Test: cmp.Or(test, n), Runs: m.Runs, Failed: m.Failed, Retried: m.Recovered,
				MedianMS: m.MedianMS, LastMS: m.LastMS, State: stateOf(occs, flaky[n]), Last: c.Runs[occs[len(occs)-1].run].Start})
		}
		rank := map[string]int{"failing": 0, "flaky": 1, "passing": 2}
		slices.SortFunc(doc.Picks, func(x, y testPick) int {
			return cmp.Or(cmp.Compare(rank[x.State], rank[y.State]), cmp.Compare(y.MedianMS, x.MedianMS), strings.Compare(x.Name, y.Name))
		})
		doc.Picks = doc.Picks[:min(len(doc.Picks), maxPicks)]
		return doc, nil
	}
	occs, ok := idx[name]
	if !ok {
		return nil, errNotFound
	}
	doc.Package, doc.Test = splitTest(name)
	doc.Metrics = occStats(c, occs)
	doc.State = stateOf(occs, flaky[name])
	byRun := map[int]testOcc{}
	for _, o := range occs {
		byRun[o.run] = o
		if o.outcome != outcomePass && doc.FirstFailure == nil {
			doc.FirstFailure = &testRef{Run: c.Runs[o.run].N, Start: c.Runs[o.run].Start}
		}
	}
	for i := max(0, len(c.Runs)-timelineRuns); i < len(c.Runs); i++ {
		run := c.Runs[i]
		mark := testMark{Run: run.N, Outcome: outcomeAbsent, Commit: run.Commit, Branch: run.Branch, Start: run.Start}
		if o, ok := byRun[i]; ok {
			mark.Outcome, mark.MS, mark.Retries = o.outcome, o.unit.MS, o.unit.Retries
		} else if run.Status == "cancelled" {
			doc.Metrics.CancelledEarly++
		}
		doc.Timeline = append(doc.Timeline, mark)
	}
	last := 0
	for _, m := range doc.Timeline {
		if m.Outcome == outcomePass {
			last = m.Run
		} else if m.Outcome != outcomeAbsent {
			doc.Marker = last
			break
		}
	}
	a.testFailures(c, &doc, occs)
	doc.Reproduce = reproduceTest(doc.Package, doc.Test, a.src.Project.Module)
	if fs, err := a.findingsOf(c); err == nil {
		if f := findingOfTest(fs, name); f != nil {
			doc.Finding = f
			p := PromptFor(*f, c, a.src.Project)
			doc.Prompt = &p
		}
	}
	return doc, nil
}

func reproduceTest(pkg, test, module string) string {
	return fmt.Sprintf("go test %s -count=1 -run '%s' -v", packageDir(pkg, module), anchored(test))
}

func findingOfTest(fs []Finding, name string) *Finding {
	best, rank := -1, 99
	order := map[string]int{insight.KindFlaky: 0, KindTestFailure: 1, KindTestTimeout: 2, insight.KindDominantTest: 3}
	for i, f := range fs {
		first, _, _ := strings.Cut(f.Subject, ", ")
		r, ok := order[f.Kind]
		if !ok || first != name {
			continue
		}
		if f.State != StateOpen {
			r += 10
		}
		if r < rank {
			best, rank = i, r
		}
	}
	if best < 0 {
		return nil
	}
	return &fs[best]
}

var (
	testDuration = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|µs|us|ms|s|m|h)\b`)
	testNumber   = regexp.MustCompile(`\b(?:0x[0-9a-fA-F]+|\d+(?:\.\d+)?)\b`)
)

func signatureOf(excerpt []string) string {
	for _, l := range excerpt {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "--- FAIL") || strings.HasPrefix(l, "FAIL") || strings.HasPrefix(l, "=== ") || l == "PASS" {
			continue
		}
		l = testDuration.ReplaceAllString(l, "<N>")
		return testNumber.ReplaceAllString(l, "<N>")
	}
	return "no output kept"
}

func (a *App) testFailures(c *Corpus, doc *testDoc, occs []testOcc) {
	type key struct{ record, step string }
	cache := map[key]StepDetail{}
	cpus := map[int]bool{}
	sigs := map[string]*testSignature{}
	var order []string
	var failed []testOcc
	for _, o := range occs {
		if o.outcome == outcomeFail {
			failed = append(failed, o)
		}
	}
	for _, o := range failed {
		cpus[c.Runs[o.run].HostCPUs] = true
	}
	for _, o := range failed[max(0, len(failed)-maxFailureIO):] {
		run := c.Runs[o.run]
		f := testFailure{Run: run.N, Commit: run.Commit, Branch: run.Branch, Step: o.unit.Step, Start: run.Start, Excerpt: []string{}}
		for _, sh := range run.Shards {
			if sh.Step != o.unit.Step {
				continue
			}
			k := key{sh.Record, stepOfRecord(run, sh)}
			d, ok := cache[k]
			if !ok {
				var err error
				if d, err = Step(a.src.Root, k.record, k.step); err != nil && !errors.Is(err, errNoStep) {
					d = StepDetail{}
				}
				cache[k] = d
			}
			for _, t := range d.Failures {
				if t.Name == doc.Test && (t.Package == doc.Package || doc.Package == "") {
					f.Excerpt, f.Timeout = t.Excerpt, t.Timeout
				}
			}
			break
		}
		f.Signature = signatureOf(f.Excerpt)
		doc.Failures = append(doc.Failures, f)
		s, ok := sigs[f.Signature]
		if !ok {
			s = &testSignature{Signature: f.Signature, FirstRun: run.N, First: run.Start, Branch: run.Branch, Runs: []int{}}
			sigs[f.Signature] = s
			order = append(order, f.Signature)
		}
		s.Count++
		s.Runs = append(s.Runs, run.N)
	}
	for _, k := range order {
		doc.Signatures = append(doc.Signatures, *sigs[k])
	}
	slices.SortStableFunc(doc.Signatures, func(x, y testSignature) int { return cmp.Compare(y.Count, x.Count) })
	for cpu := range cpus {
		if cpu > 0 {
			doc.HostCPUs = append(doc.HostCPUs, cpu)
		}
	}
	slices.Sort(doc.HostCPUs)
	slices.Reverse(doc.Failures)
}
