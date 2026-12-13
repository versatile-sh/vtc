package jest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/versatile-sh/vtc/internal/split/partition"
	"github.com/versatile-sh/vtc/internal/timing"
)

// LevelFile keeps every test file whole on one shard.
const LevelFile = "file"

// LevelTest also cuts a file that outweighs a fair shard (its per-worker share when Workers > 1) into groups of tests;
// a test its file's latest run lacked is dropped.
const LevelTest = "test"

// DefaultOverhead is the cost added to every file for Jest's per-file work that its own times do not show.
const DefaultOverhead = 5 * time.Millisecond

// DefaultStart is the wall a cut group pays to start its own Jest process, the Start the CLI plans with by default.
const DefaultStart = time.Second

// DefaultRate is the time per byte of a test file used for a file with no recorded time when no file has one.
const DefaultRate = 8 * time.Microsecond

const (
	exactItems = 64
	exactNodes = 8_000_000
)

// Options is the suite to plan (Level defaults to LevelFile, Overhead to DefaultOverhead); Start is the wall a cut must save, Files
// replaces the listing, Repeats counts files run in several projects, Workers above 1 is one shard's parallel files; Args are --flag=value.
type Options struct {
	Dir      string
	Args     []string
	Files    []File
	Repeats  map[string]int
	Times    timing.File
	Count    int
	Level    string
	Overhead time.Duration
	Start    time.Duration
	Workers  int
}

// Unit is what one shard runs: a whole file, or one group of tests of a file cut by test.
// Pattern is the --testNamePattern of a group; Tests are the names it was planned with.
type Unit struct {
	File      string
	Tests     []string
	Pattern   string
	Cost      time.Duration
	Estimated bool
}

// Shard is one part of a plan: its 1-based index, its units in path order and their total cost.
type Shard struct {
	Index int
	Count int
	Units []Unit
	Cost  time.Duration
}

// Plan is one split into exactly Count shards. Cut maps each file cut by test to its planned names and Repeats a file run in n projects to n.
// Unknown lists files costed from their size, Notes files kept whole and why; Predicted is the heaviest shard (whole files at 1/Workers of their cost) and Ideal an even share.
type Plan struct {
	Dir       string
	Args      []string
	Files     []string
	Repeats   map[string]int `json:",omitempty"`
	Shards    []Shard
	Cut       map[string][]string
	Unknown   []string
	Notes     []string
	Method    string
	Predicted time.Duration
	Ideal     time.Duration
	Workers   int `json:",omitempty"`
}

// Plan lists the suite and packs it into Count shards, minimizing the heaviest one.
func (t *Tests) Plan(ctx context.Context, opts Options) (Plan, error) {
	if opts.Files == nil {
		files, err := t.List(ctx, opts.Dir, opts.Args)
		if err != nil {
			return Plan{}, err
		}
		opts.Files = files
	}
	return Build(opts)
}

type piece struct {
	unit Unit
	id   string
}

// Build plans opts.Files into opts.Count shards without running Jest. A file costs its recorded estimate plus the
// overhead; a file with none costs its size at the median bytes-per-time of the known files, or DefaultRate.
func Build(opts Options) (Plan, error) {
	if opts.Count < 1 {
		return Plan{}, fmt.Errorf("%w: count must be positive", ErrInvalidInput)
	}
	if err := checkArgs(opts.Args); err != nil {
		return Plan{}, err
	}
	level := opts.Level
	if level == "" {
		level = LevelFile
	}
	if level != LevelFile && level != LevelTest {
		return Plan{}, fmt.Errorf("%w: level %q", ErrInvalidInput, level)
	}
	overhead := opts.Overhead
	if overhead == 0 {
		overhead = DefaultOverhead
	}
	if overhead < 0 {
		return Plan{}, fmt.Errorf("%w: negative overhead", ErrInvalidInput)
	}
	start := opts.Start
	if start < 0 {
		return Plan{}, fmt.Errorf("%w: negative start", ErrInvalidInput)
	}
	files := slices.Clone(opts.Files)
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	plan := Plan{Dir: opts.Dir, Args: slices.Clone(opts.Args), Cut: map[string][]string{}}
	for i, f := range files {
		if f.Path == "" || f.Size < 0 || (i > 0 && files[i-1].Path == f.Path) {
			return Plan{}, fmt.Errorf("%w: file %q", ErrInvalidInput, f.Path)
		}
		plan.Files = append(plan.Files, f.Path)
		if n := opts.Repeats[f.Path]; n > 1 {
			if plan.Repeats == nil {
				plan.Repeats = map[string]int{}
			}
			plan.Repeats[f.Path] = n
		}
	}
	costs := costFiles(files, opts.Times)
	var total time.Duration
	for _, c := range costs {
		total += c.est + overhead
		if c.guess {
			plan.Unknown = append(plan.Unknown, c.path)
		}
	}
	plan.Ideal = (total + time.Duration(opts.Count) - 1) / time.Duration(opts.Count)
	limit := plan.Ideal
	if opts.Workers > 1 {
		plan.Workers = opts.Workers
		limit = max(time.Millisecond, plan.Ideal/time.Duration(opts.Workers))
	}

	var pieces []piece
	for _, c := range costs {
		if level == LevelTest && opts.Count > 1 && c.est+overhead > limit && !c.guess && plan.Repeats[c.path] == 0 {
			cut, note := cutFile(c, opts.Times, limit, opts.Count, overhead, start)
			if note != "" {
				plan.Notes = append(plan.Notes, note)
			}
			if len(cut) > 0 {
				names := []string{}
				for _, p := range cut {
					names = append(names, p.unit.Tests...)
				}
				slices.Sort(names)
				plan.Cut[c.path] = names
				pieces = append(pieces, cut...)
				continue
			}
		}
		pieces = append(pieces, piece{id: c.path, unit: Unit{File: c.path, Cost: c.est + overhead, Estimated: c.guess}})
	}
	items := make([]partition.Item, len(pieces))
	byID := make(map[string]Unit, len(pieces))
	weight := map[string]time.Duration{}
	for i, p := range pieces {
		w := p.unit.Cost
		if plan.Workers > 1 && p.unit.Pattern == "" {
			w = max(1, w/time.Duration(plan.Workers))
		}
		items[i] = partition.Item{ID: p.id, Weight: w}
		byID[p.id], weight[p.id] = p.unit, w
	}
	res, err := partition.Split(items, opts.Count, partition.Budget{MaxItems: exactItems, MaxNodes: exactNodes})
	if err != nil {
		return Plan{}, err
	}
	plan.Method = res.Method
	for i, bin := range res.Bins {
		shard := Shard{Index: i + 1, Count: opts.Count}
		for _, id := range bin.IDs {
			u := byID[id]
			shard.Units = append(shard.Units, u)
			shard.Cost += weight[id]
		}
		slices.SortFunc(shard.Units, func(a, b Unit) int {
			if c := strings.Compare(a.File, b.File); c != 0 {
				return c
			}
			return strings.Compare(a.Pattern, b.Pattern)
		})
		plan.Predicted = max(plan.Predicted, shard.Cost)
		plan.Shards = append(plan.Shards, shard)
	}
	return plan, nil
}

type fileCost struct {
	path  string
	est   time.Duration
	guess bool
}

func costFiles(files []File, times timing.File) []fileCost {
	out := make([]fileCost, len(files))
	var rates []float64
	for i, f := range files {
		out[i].path = f.Path
		if d, ok := times.Estimate(f.Path); ok {
			out[i].est = d
			if f.Size > 0 {
				rates = append(rates, float64(d)/float64(f.Size))
			}
		} else {
			out[i].guess = true
		}
	}
	rate := float64(DefaultRate)
	if len(rates) > 0 {
		slices.Sort(rates)
		rate = rates[len(rates)/2]
	}
	for i, f := range files {
		if out[i].guess {
			out[i].est = time.Duration(rate * float64(f.Size))
		}
	}
	return out
}

// MaxPatternBytes is the longest name pattern a group may carry; a file that would need more runs whole.
const MaxPatternBytes = 24 << 10

func foldKey(name string) string {
	var b strings.Builder
	for _, r := range name {
		low := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			low = min(low, f)
		}
		b.WriteRune(low)
	}
	return b.String()
}

type atom struct {
	names []string
	est   time.Duration
}

func cutFile(c fileCost, times timing.File, ideal time.Duration, k int, overhead, start time.Duration) ([]piece, string) {
	prefix := c.path + Sep
	atoms := map[string]*atom{}
	var sum time.Duration
	fileAt := newest(times, c.path)
	for id := range times.Units {
		name, ok := strings.CutPrefix(id, prefix)
		if !ok || newest(times, id).Before(fileAt) {
			continue
		}
		d, _ := times.Estimate(id)
		key := foldKey(name)
		if atoms[key] == nil {
			atoms[key] = &atom{}
		}
		atoms[key].names = append(atoms[key].names, name)
		atoms[key].est += d
		sum += d
	}
	load := max(0, c.est-sum)
	var longest time.Duration
	for _, a := range atoms {
		longest = max(longest, a.est)
	}
	target := max(ideal, longest+load+overhead)
	groups := min(k, len(atoms), int((c.est+overhead+target-1)/target))
	if groups < 2 {
		return nil, ""
	}
	list := make([]*atom, 0, len(atoms))
	for _, a := range atoms {
		slices.Sort(a.names)
		list = append(list, a)
	}
	slices.SortFunc(list, func(a, b *atom) int {
		if a.est != b.est {
			return int(b.est - a.est)
		}
		return slices.Compare(a.names, b.names)
	})
	type bucket struct {
		names []string
		cost  time.Duration
	}
	buckets := make([]bucket, groups)
	for _, a := range list {
		best := 0
		for i := 1; i < groups; i++ {
			if buckets[i].cost < buckets[best].cost {
				best = i
			}
		}
		buckets[best].names = append(buckets[best].names, a.names...)
		buckets[best].cost += a.est
	}
	slices.SortFunc(buckets, func(a, b bucket) int {
		if a.cost != b.cost {
			return int(b.cost - a.cost)
		}
		return slices.Compare(a.names, b.names)
	})
	whole := c.est + overhead
	if gain := whole - max(buckets[0].cost+load+overhead, ideal); gain <= start {
		return nil, fmt.Sprintf("%s runs whole: cutting it saves %s, not more than a Jest start (%s)", c.path, max(0, gain).Round(time.Millisecond), start)
	}
	rest := len(buckets) - 1
	var others []string
	for _, b := range buckets[:rest] {
		others = append(others, b.names...)
	}
	out := make([]piece, groups)
	for i, b := range buckets {
		slices.Sort(b.names)
		u := Unit{File: c.path, Tests: b.names, Cost: load + b.cost + overhead}
		if i == rest {
			u.Pattern = restPattern(others)
		} else {
			u.Pattern = namesPattern(b.names)
		}
		if len(u.Pattern) > MaxPatternBytes {
			return nil, fmt.Sprintf("%s runs whole: cutting it needs a name pattern over %d bytes", c.path, MaxPatternBytes)
		}
		out[i] = piece{id: fmt.Sprintf("%s%s#%d", c.path, Sep, i), unit: u}
	}
	return out, ""
}

func newest(times timing.File, unit string) time.Time {
	var at time.Time
	for _, s := range times.Units[unit].Samples {
		if s.At.After(at) {
			at = s.At
		}
	}
	return at
}
