// Package ci freezes a go test listing into a plan of n shards for n machines, describes what one shard runs,
// reads what it ran and checks that the records of all shards cover the plan exactly once.
package ci

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/split/gotest"
	"github.com/versatile-sh/shinsoku/split/partition"
	"github.com/versatile-sh/shinsoku/timing"
)

// Schema is the version of the plan and record files this package writes.
const Schema = 1

// Splitter is the timing identity of every plan: the gotest splitter.
const Splitter = "gotest"

// ErrInvalid reports a plan or a record that cannot be used.
var ErrInvalid = errors.New("invalid plan or record")

const (
	exactItems = 64
	exactNodes = 2_000_000
	evenWeight = time.Millisecond
)

// Identity is what must be equal between the machine that planned and every machine that runs a shard.
type Identity struct {
	Tree      string `json:"tree"`
	Flags     string `json:"flags"`
	GOFLAGS   string `json:"goflags"`
	Toolchain string `json:"toolchain"`
}

// Diff names every field of id that differs from want, as "field: want → got".
func (id Identity) Diff(want Identity) []string {
	var out []string
	add := func(name, w, g string) {
		if w != g {
			out = append(out, fmt.Sprintf("%s: %q in the plan, %q here", name, w, g))
		}
	}
	add("tree", want.Tree, id.Tree)
	add("flags", want.Flags, id.Flags)
	add("GOFLAGS", want.GOFLAGS, id.GOFLAGS)
	add("toolchain", want.Toolchain, id.Toolchain)
	return out
}

// Listing is the frozen package list of a plan and the top-level tests of each package it cuts by test.
type Listing struct {
	Packages []string            `json:"packages"`
	Tests    map[string][]string `json:"tests,omitempty"`
}

func (l Listing) gotest() gotest.Listing {
	tests := l.Tests
	if tests == nil {
		tests = map[string][]string{}
	}
	return gotest.Listing{Packages: l.Packages, Tests: tests}
}

// Shard is one machine's part of a plan: its index from 0, the units it runs and their estimated total.
type Shard struct {
	Index      int      `json:"index"`
	Units      []string `json:"units"`
	EstimateMS int64    `json:"estimate_ms"`
}

// Plan is the frozen listing of a task, its identity, and the units of each shard. A unit is an import path, or
// "path Test" for a top-level test of a package cut by test.
type Plan struct {
	Schema      int      `json:"schema"`
	Gate        string   `json:"gate"`
	Task        string   `json:"task"`
	Dir         string   `json:"dir,omitempty"`
	Patterns    []string `json:"patterns"`
	Identity    Identity `json:"identity"`
	Head        string   `json:"head,omitempty"`
	Listing     Listing  `json:"listing"`
	Cut         []string `json:"cut,omitempty"`
	Digest      string   `json:"listing_digest"`
	Method      string   `json:"method"`
	Even        bool     `json:"even,omitempty"`
	Unknown     []string `json:"unknown,omitempty"`
	MedianMS    int64    `json:"median_ms,omitempty"`
	PredictedMS int64    `json:"predicted_ms"`
	IdealMS     int64    `json:"ideal_ms"`
	Shards      []Shard  `json:"shards"`
}

// Input is what Build plans from: the gate and task, its listing (Tests holds the tests of packages that may be cut;
// one whose -run pattern would pass gotest.PatternBudget stays whole), the timings and the shard count.
type Input struct {
	Gate     string
	Task     string
	Dir      string
	Patterns []string
	Identity Identity
	Head     string
	Packages []string
	Tests    map[string][]string
	CutTests bool
	Times    timing.File
	Shards   int
}

// Build assigns the units of in to in.Shards shards, minimizing the slowest one. Unknown units are estimated at the
// median of the known ones; with none known, every unit weighs the same and the plan is marked Even.
func Build(in Input) (Plan, error) {
	if in.Shards < 1 {
		return Plan{}, fmt.Errorf("%w: the shard count must be at least 1", ErrInvalid)
	}
	if in.Task == "" {
		return Plan{}, fmt.Errorf("%w: no task", ErrInvalid)
	}
	pkgs := slices.Compact(slices.Sorted(slices.Values(in.Packages)))
	est := estimator{times: in.Times, tests: in.Tests, known: map[string]time.Duration{}}
	cut := in.cut(pkgs, &est)
	listing := Listing{Packages: pkgs, Tests: map[string][]string{}}
	var units []string
	for _, p := range pkgs {
		if !slices.Contains(cut, p) {
			units = append(units, p)
			continue
		}
		tests := slices.Compact(slices.Sorted(slices.Values(in.Tests[p])))
		listing.Tests[p] = tests
		for _, t := range tests {
			units = append(units, p+" "+t)
		}
	}
	p := Plan{Schema: Schema, Gate: in.Gate, Task: in.Task, Dir: in.Dir, Patterns: slices.Clone(in.Patterns), Identity: in.Identity, Head: in.Head,
		Listing: listing, Cut: cut}
	p.Digest = digest(listing, cut)
	items, total := est.items(units, &p)
	res, err := partition.Split(items, in.Shards, partition.Budget{MaxItems: exactItems, MaxNodes: exactNodes})
	if err != nil {
		return Plan{}, fmt.Errorf("partition %d units into %d shards: %w", len(items), in.Shards, err)
	}
	p.Method = res.Method
	p.IdealMS = (total / time.Duration(in.Shards)).Milliseconds()
	for i, b := range res.Bins {
		p.Shards = append(p.Shards, Shard{Index: i, Units: slices.Clone(b.IDs), EstimateMS: b.Weight.Milliseconds()})
		p.PredictedMS = max(p.PredictedMS, b.Weight.Milliseconds())
	}
	if p.Even {
		p.PredictedMS, p.IdealMS = 0, 0
		for i := range p.Shards {
			p.Shards[i].EstimateMS = 0
		}
	}
	return p, nil
}

func (in Input) cut(pkgs []string, est *estimator) []string {
	if !in.CutTests || in.Shards < 2 {
		return nil
	}
	var total time.Duration
	weights := map[string]time.Duration{}
	for _, p := range pkgs {
		d, ok := est.pkg(p, in.Tests[p])
		if !ok {
			continue
		}
		weights[p] = d
		total += d
	}
	target := total / time.Duration(in.Shards)
	var out []string
	for _, p := range pkgs {
		if target > 0 && weights[p] > target && len(in.Tests[p]) > 1 && len(gotest.RunPattern(in.Tests[p])) <= gotest.PatternBudget {
			out = append(out, p)
		}
	}
	return out
}

type estimator struct {
	times timing.File
	tests map[string][]string
	known map[string]time.Duration
}

func (e *estimator) unit(id string) (time.Duration, bool) {
	if d, ok := e.known[id]; ok {
		return d, true
	}
	d, ok := e.times.Estimate(id)
	if ok {
		e.known[id] = d
	}
	return d, ok
}

func (e *estimator) pkg(p string, tests []string) (time.Duration, bool) {
	if d, ok := e.unit(p); ok {
		return d, true
	}
	var sum time.Duration
	found := false
	for _, t := range tests {
		if d, ok := e.unit(p + " " + t); ok {
			sum, found = sum+d, true
		}
	}
	return sum, found
}

func (e *estimator) items(units []string, p *Plan) ([]partition.Item, time.Duration) {
	weights := make(map[string]time.Duration, len(units))
	var known []time.Duration
	for _, u := range units {
		d, ok := e.unit(u)
		if !ok && !strings.Contains(u, " ") {
			d, ok = e.pkg(u, e.tests[u])
		}
		if ok {
			weights[u] = d
			known = append(known, d)
			continue
		}
		p.Unknown = append(p.Unknown, u)
	}
	median := evenWeight
	if len(known) == 0 {
		p.Even, p.Unknown = true, nil
	} else {
		slices.Sort(known)
		median = known[(len(known)-1)/2]
		p.MedianMS = median.Milliseconds()
	}
	items := make([]partition.Item, 0, len(units))
	var total time.Duration
	for _, u := range units {
		d, ok := weights[u]
		if !ok {
			d = median
		}
		items = append(items, partition.Item{ID: u, Weight: d})
		total += d
	}
	return items, total
}

func digest(l Listing, cut []string) string {
	h := sha256.New()
	for _, p := range l.Packages {
		fmt.Fprintf(h, "p %s\n", p)
	}
	for _, p := range slices.Sorted(maps.Keys(l.Tests)) {
		for _, t := range l.Tests[p] {
			fmt.Fprintf(h, "t %s %s\n", p, t)
		}
	}
	for _, p := range cut {
		fmt.Fprintf(h, "c %s\n", p)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// Bytes encodes the plan as indented JSON; the same plan always gives the same bytes.
func (p Plan) Bytes() ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ID is the digest of the plan file's bytes, which every shard record carries.
func ID(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParsePlan reads a plan file and refuses one whose listing does not match its digest or whose shards do not
// cover its units exactly once.
func ParsePlan(data []byte) (Plan, error) {
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return Plan{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if p.Schema != Schema {
		return Plan{}, fmt.Errorf("%w: schema %d, this shinsoku reads %d", ErrInvalid, p.Schema, Schema)
	}
	if got := digest(p.Listing, p.Cut); got != p.Digest {
		return Plan{}, fmt.Errorf("%w: the listing does not match its digest %s", ErrInvalid, p.Digest)
	}
	seen := map[string]int{}
	for i, s := range p.Shards {
		if s.Index != i {
			return Plan{}, fmt.Errorf("%w: shard %d is at position %d", ErrInvalid, s.Index, i)
		}
		for _, u := range s.Units {
			seen[u]++
		}
	}
	for _, u := range p.units() {
		if seen[u] != 1 {
			return Plan{}, fmt.Errorf("%w: unit %q is in %d shards", ErrInvalid, u, seen[u])
		}
		delete(seen, u)
	}
	if len(seen) > 0 {
		return Plan{}, fmt.Errorf("%w: units outside the listing: %s", ErrInvalid, strings.Join(slices.Sorted(maps.Keys(seen)), ", "))
	}
	return p, nil
}

func (p Plan) units() []string {
	var out []string
	for _, pkg := range p.Listing.Packages {
		if !slices.Contains(p.Cut, pkg) {
			out = append(out, pkg)
			continue
		}
		for _, t := range p.Listing.Tests[pkg] {
			out = append(out, pkg+" "+t)
		}
	}
	return out
}

// Invocation is one go test command of a shard: the packages it names and, for a cut package, the -run pattern.
type Invocation struct {
	Packages []string
	Run      string
}

// Invocations returns the go test commands that run shard i: its whole packages in one, then one per cut package.
func (p Plan) Invocations(i int) ([]Invocation, error) {
	if i < 0 || i >= len(p.Shards) {
		return nil, fmt.Errorf("%w: shard %d, the plan has shards 0 to %d", ErrInvalid, i, len(p.Shards)-1)
	}
	var whole []string
	tests := map[string][]string{}
	for _, u := range p.Shards[i].Units {
		pkg, test, isTest := strings.Cut(u, " ")
		if !isTest {
			whole = append(whole, pkg)
			continue
		}
		tests[pkg] = append(tests[pkg], test)
	}
	var out []Invocation
	if len(whole) > 0 {
		out = append(out, Invocation{Packages: whole})
	}
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		out = append(out, Invocation{Packages: []string{pkg}, Run: gotest.RunPattern(tests[pkg])})
	}
	return out, nil
}

// Command returns the shell line that runs inv with go test -json, the flags, the -run pattern and the extra words,
// every word quoted for sh.
func (inv Invocation) Command(flags string, extra ...string) string {
	words := append([]string{"go", "test", "-json"}, strings.Fields(flags)...)
	if inv.Run != "" {
		words = append(words, "-run", inv.Run)
	}
	words = append(append(words, extra...), inv.Packages...)
	for i, w := range words {
		words[i] = Quote(w)
	}
	return strings.Join(words, " ")
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote returns s as one sh word: unchanged when it holds only safe characters, else single-quoted.
func Quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Summary is one line on the plan's balance: shards, method, predicted slowest shard against the ideal.
func (p Plan) Summary() string {
	units := len(p.units())
	if p.Even {
		return fmt.Sprintf("%d units in %d shards, spread evenly by count: no timing is recorded for any of them", units, len(p.Shards))
	}
	line := fmt.Sprintf("%d units in %d shards by %s: predicted slowest shard %s, ideal %s", units, len(p.Shards), p.Method,
		ms(p.PredictedMS), ms(p.IdealMS))
	if n := len(p.Unknown); n > 0 {
		line += fmt.Sprintf("; %d never timed, estimated at the median %s", n, ms(p.MedianMS))
	}
	return line
}

func ms(v int64) string {
	return (time.Duration(v) * time.Millisecond).Round(10 * time.Millisecond).String()
}
