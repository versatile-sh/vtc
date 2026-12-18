// Package ui serves vtc ui: a local web app over the run records of one project, with the findings, prompts and
// handoffs it derives from them; it reads only files under the project and writes only under .vtc/ui.
package ui

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

// MaxRecords is the most run records the app reads, newest first.
const MaxRecords = 1000

// FlakyTest is one test vtc flaky reports: how often it failed, in how many runs, from which source and when last.
type FlakyTest struct {
	Name   string    `json:"name"`
	Failed int       `json:"failed"`
	Runs   int       `json:"runs"`
	Source string    `json:"source"`
	Last   time.Time `json:"last"`
	Label  string    `json:"label,omitempty"`
}

// Project names the repository the app serves: its module, remote, default branch, config and gates.
type Project struct {
	Name          string   `json:"name"`
	Dir           string   `json:"dir"`
	Module        string   `json:"module,omitempty"`
	Remote        string   `json:"remote,omitempty"`
	DefaultBranch string   `json:"default_branch"`
	Branch        string   `json:"branch,omitempty"`
	Config        string   `json:"config,omitempty"`
	Gates         []string `json:"gates"`
}

// Git answers the questions the app asks of the repository; a nil Git answers none.
type Git interface {
	IsAncestor(ctx context.Context, commit, branch string) bool
	Subject(ctx context.Context, commit string) string
}

// Source is where the app reads: the run records, its own state folder, the project, the flaky tests and git.
type Source struct {
	Root    string
	State   string
	Project Project
	Flaky   func() ([]FlakyTest, error)
	Git     Git
	Now     func() time.Time
	Errors  io.Writer
}

// Shard is one step of a run, or one CI shard record: its time against the plan and the units it held.
type Shard struct {
	Index      int      `json:"index"`
	Step       string   `json:"step"`
	Record     string   `json:"record"`
	Status     string   `json:"status"`
	WallMS     int64    `json:"wall_ms"`
	EstimateMS int64    `json:"estimate_ms"`
	CPUMS      int64    `json:"cpu_ms"`
	StartMS    int64    `json:"start_ms"`
	Packages   int      `json:"packages"`
	Tests      int      `json:"tests"`
	TopUnit    string   `json:"top_unit,omitempty"`
	TopMS      int64    `json:"top_ms"`
	Whole      bool     `json:"whole"`
	Failed     []string `json:"failed"`
	Retried    []string `json:"retried"`
}

// Run is one run as the app shows it: a local run record, or the shard records of one CI run grouped together.
type Run struct {
	N          int            `json:"n"`
	ID         string         `json:"id"`
	Records    []string       `json:"records"`
	Kind       string         `json:"kind"`
	Gate       string         `json:"gate,omitempty"`
	Task       string         `json:"task,omitempty"`
	Branch     string         `json:"branch,omitempty"`
	Commit     string         `json:"commit"`
	Dirty      bool           `json:"dirty"`
	Start      time.Time      `json:"start"`
	End        time.Time      `json:"end"`
	WallMS     int64          `json:"wall_ms"`
	CPUMS      int64          `json:"cpu_ms"`
	PeakRSSKiB int64          `json:"peak_rss_kib"`
	PlanMS     int64          `json:"plan_ms"`
	Status     string         `json:"status"`
	Mode       string         `json:"mode,omitempty"`
	HostCPUs   int            `json:"host_cpus"`
	Full       bool           `json:"full"`
	ShardsOf   int            `json:"shards_of"`
	Shards     []Shard        `json:"shards"`
	Missing    []int          `json:"missing_shards,omitempty"`
	Tests      []runrec.Unit  `json:"-"`
	Packages   []runrec.Unit  `json:"-"`
	Flaky      []runrec.Flaky `json:"-"`
	Hints      []runrec.Hint  `json:"-"`
	Cache      runrec.Cache   `json:"cache"`
}

// Corpus is every run the app knows, oldest first, with the numbers it gave them.
type Corpus struct {
	Runs    []Run
	byID    map[string]int
	Skipped int
	Version string
}

// Get returns the run of the id or number given.
func (c *Corpus) Get(ref string) (Run, bool) {
	ref = strings.TrimPrefix(ref, "#")
	if n, err := strconv.Atoi(ref); err == nil {
		for _, r := range c.Runs {
			if r.N == n {
				return r, true
			}
		}
		return Run{}, false
	}
	i, ok := c.byID[ref]
	if !ok {
		return Run{}, false
	}
	return c.Runs[i], true
}

// Latest returns the newest run that keep accepts.
func (c *Corpus) Latest(keep func(Run) bool) (Run, bool) {
	for i := len(c.Runs) - 1; i >= 0; i-- {
		if keep == nil || keep(c.Runs[i]) {
			return c.Runs[i], true
		}
	}
	return Run{}, false
}

// Version is a cheap signature of the records on disk: the newest names and their count.
func Version(root string) string {
	names := runrec.List(root)
	if len(names) == 0 {
		return "0"
	}
	last := names[len(names)-1]
	var mod int64
	if fi, err := os.Stat(filepath.Join(root, last, runrec.File)); err == nil {
		mod = fi.ModTime().UnixNano()
	}
	return fmt.Sprintf("%d-%s-%d", len(names), last, mod)
}

// Load reads the newest MaxRecords records of root, groups the CI shards of one run and numbers every run through the
// ledger of state, so a run keeps its number as records come and go.
func Load(root, state string) (*Corpus, error) {
	names := runrec.List(root)
	names = names[max(0, len(names)-MaxRecords):]
	c := &Corpus{byID: map[string]int{}, Version: Version(root)}
	var recs []runrec.Record
	for _, name := range names {
		r, err := runrec.Load(root, name)
		if err != nil {
			c.Skipped++
			continue
		}
		recs = append(recs, r)
	}
	slices.SortStableFunc(recs, func(a, b runrec.Record) int { return cmp.Or(a.Start.Compare(b.Start), strings.Compare(a.ID, b.ID)) })
	group := map[string]int{}
	for _, r := range recs {
		if r.Kind == runrec.KindShard && r.Shard != nil {
			key := strings.Join([]string{r.Git.Commit, r.Task, strconv.Itoa(r.Shard.Of)}, "|")
			if i, ok := group[key]; ok {
				addShardRecord(&c.Runs[i], r)
				continue
			}
			group[key] = len(c.Runs)
			run := newRun(r)
			run.ShardsOf = r.Shard.Of
			addShardRecord(&run, r)
			c.Runs = append(c.Runs, run)
			continue
		}
		c.Runs = append(c.Runs, localRun(r))
	}
	for i := range c.Runs {
		finish(&c.Runs[i])
	}
	if err := number(state, c.Runs); err != nil {
		return nil, err
	}
	for i, r := range c.Runs {
		c.byID[r.ID] = i
		for _, rec := range r.Records {
			c.byID[rec] = i
		}
	}
	return c, nil
}

func newRun(r runrec.Record) Run {
	return Run{ID: r.ID, Kind: r.Kind, Gate: r.Gate, Task: r.Task, Branch: r.Git.Branch, Commit: r.Git.Commit, Dirty: r.Git.Dirty,
		Start: r.Start, End: r.End, Mode: r.Mode, HostCPUs: r.HostCPUs, Status: r.Status, Shards: []Shard{}}
}

func localRun(r runrec.Record) Run {
	run := newRun(r)
	run.Records = []string{r.ID}
	run.WallMS, run.CPUMS, run.PeakRSSKiB = r.WallMS, r.CPUMS, r.PeakRSSKiB
	run.Tests, run.Packages, run.Flaky, run.Hints, run.Cache = r.Tests, r.Packages, r.Flaky, r.Hints, r.Cache
	for _, s := range r.Steps {
		run.Shards = append(run.Shards, Shard{Index: len(run.Shards), Step: s.ID, Record: r.ID, Status: s.Status, WallMS: s.WallMS,
			EstimateMS: s.EstimateMS, CPUMS: s.CPUMS, StartMS: s.StartOffsetMS})
	}
	run.ShardsOf = len(run.Shards)
	return run
}

func addShardRecord(run *Run, r runrec.Record) {
	run.Records = append(run.Records, r.ID)
	if r.Start.Before(run.Start) {
		run.Start = r.Start
	}
	if r.End.After(run.End) {
		run.End = r.End
	}
	run.CPUMS += r.CPUMS
	run.PeakRSSKiB = max(run.PeakRSSKiB, r.PeakRSSKiB)
	run.Status = worse(run.Status, r.Status)
	run.Tests, run.Packages = append(run.Tests, r.Tests...), append(run.Packages, r.Packages...)
	run.Flaky, run.Hints = append(run.Flaky, r.Flaky...), append(run.Hints, r.Hints...)
	run.Cache.Units += r.Cache.Units
	run.Cache.Hits += r.Cache.Hits
	run.Cache.Misses += r.Cache.Misses
	run.Cache.SavedMS += r.Cache.SavedMS
	var est, cpu int64
	steps := make(map[string]bool, len(r.Steps))
	for _, s := range r.Steps {
		est += s.EstimateMS
		cpu += s.CPUMS
		steps[s.ID] = true
	}
	retag := func(units []runrec.Unit) {
		for i := range units {
			if steps[units[i].Step] {
				units[i].Step = r.ID
			}
		}
	}
	retag(run.Tests)
	retag(run.Packages)
	run.Shards = append(run.Shards, Shard{Index: r.Shard.Index, Step: r.ID, Record: r.ID, Status: r.Status, WallMS: r.WallMS, EstimateMS: est,
		CPUMS: cpu, StartMS: r.Start.Sub(run.Start).Milliseconds()})
	slices.SortFunc(run.Shards, func(a, b Shard) int { return cmp.Compare(a.Index, b.Index) })
}

var statusRank = map[string]int{"passed": 0, "unaffected": 0, "cached": 0, "skipped": 0, "cancelled": 1, "failed": 2}

func worse(a, b string) string {
	if a == "" || statusRank[b] > statusRank[a] {
		return b
	}
	return a
}

func finish(run *Run) {
	if run.Kind == runrec.KindShard {
		run.WallMS = run.End.Sub(run.Start).Milliseconds()
		for i := range run.Shards {
			run.Shards[i].StartMS = max(0, run.Shards[i].StartMS)
		}
	}
	at := map[string]int{}
	for i, s := range run.Shards {
		at[s.Step] = i
		run.PlanMS = max(run.PlanMS, s.EstimateMS)
	}
	run.Full = run.Cache.Unaffected == 0 && run.Status != "cancelled"
	if run.Kind == runrec.KindShard {
		run.Full = run.Full && len(run.Shards) == run.ShardsOf
		seen := map[int]bool{}
		for _, s := range run.Shards {
			seen[s.Index] = true
		}
		for i := range run.ShardsOf {
			if !seen[i] {
				run.Missing = append(run.Missing, i)
			}
		}
		if len(run.Missing) > 0 {
			run.Status = worse(run.Status, "failed")
		}
	}
	for _, p := range run.Packages {
		if i, ok := at[p.Step]; ok {
			sh := &run.Shards[i]
			sh.Packages++
			if p.MS > sh.TopMS {
				sh.TopUnit, sh.TopMS = p.Name, p.MS
			}
		}
	}
	for _, t := range run.Tests {
		i, ok := at[t.Step]
		if !ok {
			continue
		}
		sh := &run.Shards[i]
		sh.Tests++
		if t.Outcome == "fail" {
			sh.Failed = append(sh.Failed, t.Name)
		}
		if t.Retries > 0 || t.Flaky != "" {
			sh.Retried = append(sh.Retried, t.Name)
		}
	}
	for i := range run.Shards {
		sh := &run.Shards[i]
		sh.Failed, sh.Retried = nonNil(sh.Failed), nonNil(sh.Retried)
		var top runrec.Unit
		for _, t := range run.Tests {
			if t.Step == sh.Step && t.MS > top.MS {
				top = t
			}
		}
		if top.Name != "" && sh.TopMS > 0 && top.MS*2 >= sh.TopMS {
			sh.TopUnit, sh.TopMS = top.Name, top.MS
			sh.Whole = sh.WallMS > 0 && top.MS*2 >= sh.WallMS
		}
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
