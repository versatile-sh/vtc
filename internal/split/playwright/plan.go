// Package playwright plans, runs, checks and merges shards of a Playwright suite by recorded time.
// It runs npx playwright as an external program and depends only on the standard library.
package playwright

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/split/partition"
)

// Times maps a test id to a recorded duration. An absent id is unknown and takes a file-level estimate.
type Times map[string]time.Duration

// Runner runs a program in a directory and returns its standard output.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// Tests lists and plans a Playwright suite through an injected Runner.
type Tests struct {
	run  Runner
	read Sources
}

// New returns a Tests that runs Playwright through r.
func New(r Runner) (*Tests, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil runner", ErrInvalidInput)
	}
	return &Tests{run: r}, nil
}

// Mode is how a shard selects its tests.
type Mode string

// ModeList passes --test-list, ModeGrep passes an anchored --grep, and ModeShard passes Playwright's own --shard i/k.
const (
	ModeList  Mode = "test-list"
	ModeGrep  Mode = "grep"
	ModeShard Mode = "shard"
)

// LevelAuto keeps files whole and cuts only a file heavier than an even share, where Playwright itself would run its tests apart.
const LevelAuto = "auto"

// Overhead is the time a file costs each shard that runs any of its tests, and the time a shard costs to start.
type Overhead struct {
	File   time.Duration `json:"file_ns"`
	Worker time.Duration `json:"worker_ns"`
}

// DefaultTest is the time given to a test with no recorded time and no timed sibling in its file.
const DefaultTest = 5 * time.Second

// DefaultOverhead is the overhead used when none is given: half a second a file and five seconds a shard.
var DefaultOverhead = Overhead{File: 500 * time.Millisecond, Worker: 5 * time.Second}

const (
	maxGrep       = 100 << 10
	maxCKKItems   = 500
	maxCKKNodes   = 20_000
	maxCKKShards  = 6
	noTimesReason = "no timings recorded yet, so Playwright's own --shard i/k splits the suite; run once and merge the timings to balance by time"
)

// Input is the listing, arguments, times and split shape; Mode is ModeList or ModeGrep, downgraded to ModeShard when it must, even when Narrowed if its --grep outgrows a command line, which then runs the whole suite.
// Workers above 1 cuts files into tests and packs worker lanes, scheduled per file as Playwright does (per test when FullyParallel). Output is Plan's.
type Input struct {
	Listing       Listing
	Args          []string
	Times         Times
	Count         int
	Level         string
	Mode          Mode
	Reporters     []string
	Shared        []string
	Overhead      Overhead
	Default       time.Duration
	Workers       int
	FullyParallel bool
	Narrowed      bool
	Output        string
	inOrder       bool
}

// Shard is one part of a plan: the tests it runs in listing order, their --test-list rows, its estimate, its files and its worker lanes.
// A shard with no IDs in ModeList or ModeGrep runs nothing; Lanes is set only when the plan packs worker lanes.
type Shard struct {
	Index int             `json:"index"`
	Count int             `json:"count"`
	IDs   []string        `json:"ids"`
	Lines []string        `json:"lines"`
	Cost  time.Duration   `json:"cost_ns"`
	Files int             `json:"files"`
	Lanes []time.Duration `json:"lanes_ns,omitempty"`
}

// Plan is one split into exactly Count shards. Reason says why Mode is ModeShard; Method is the partition method; Known counts the tests with a
// recorded time; Digest freezes the listing; Changed is the base of a narrowed plan; Output is the folder in which each shard writes to its own.
type Plan struct {
	Dir       string   `json:"dir"`
	Args      []string `json:"args"`
	Reporters []string `json:"reporters"`
	Tests     []Test   `json:"tests"`
	Shards    []Shard  `json:"shards"`
	Shared    []string `json:"shared,omitempty"`
	Mode      Mode     `json:"mode"`
	Reason    string   `json:"reason,omitempty"`
	Method    string   `json:"method,omitempty"`
	Known     int      `json:"known"`
	Digest    string   `json:"digest"`
	Overhead  Overhead `json:"overhead"`
	Notes     []string `json:"notes,omitempty"`
	Changed   string   `json:"changed,omitempty"`
	Output    string   `json:"output,omitempty"`
}

// Options is the suite to plan: the directory, the user's arguments, the times and the split.
// A nil Overhead takes DefaultOverhead; a zero Default takes DefaultTest; Level defaults to LevelAuto.
type Options struct {
	Dir       string
	Args      []string
	Times     Times
	Count     int
	Level     string
	Reporters []string
	Shared    []string
	Overhead  *Overhead
	Default   time.Duration
}

// Plan lists the suite, reads the Playwright version and builds the plan.
// Playwright 1.56 and later select by --test-list; older ones by an anchored --grep.
func (t *Tests) Plan(ctx context.Context, opts Options) (Plan, error) {
	if opts.Dir == "" {
		return Plan{}, fmt.Errorf("%w: empty directory", ErrInvalidInput)
	}
	listing, err := t.List(ctx, opts.Dir, opts.Args)
	if err != nil {
		return Plan{}, err
	}
	_, supported, err := t.Support(ctx, opts.Dir, listing)
	if err != nil {
		return Plan{}, err
	}
	in := Input{Listing: listing, Args: opts.Args, Times: opts.Times, Count: opts.Count, Level: opts.Level, Mode: ModeGrep,
		Reporters: opts.Reporters, Shared: opts.Shared, Overhead: DefaultOverhead, Default: opts.Default, Output: listing.Output(opts.Dir)}
	if supported {
		in.Mode = ModeList
	}
	if opts.Overhead != nil {
		in.Overhead = *opts.Overhead
	}
	p, err := Build(in)
	p.Dir = opts.Dir
	return p, err
}

type piece struct {
	key, project, file string
	ids                []string
	cost               time.Duration
	apart              bool
}

// Build packs the listing into Count shards by recorded time and overhead, keeping each serial group on one shard.
// At the auto level it also tries a test-level split and keeps it when its slowest shard is cheaper. It is pure: the same input gives the same plan.
func Build(in Input) (Plan, error) {
	level, err := levelOf(in.Level)
	if err != nil {
		return Plan{}, err
	}
	if in.Count < 1 {
		return Plan{}, fmt.Errorf("%w: count must be positive", ErrInvalidInput)
	}
	if err := checkReporters(in.Reporters); err != nil {
		return Plan{}, err
	}
	if err := CheckArgs(in.Args); err != nil {
		return Plan{}, err
	}
	if in.Overhead.File < 0 || in.Overhead.Worker < 0 || in.Default < 0 {
		return Plan{}, fmt.Errorf("%w: negative overhead or default", ErrInvalidInput)
	}
	dflt := in.Default
	if dflt == 0 {
		dflt = DefaultTest
	}
	in.Shared = in.Listing.shared(in.Shared)
	in.inOrder = level == LevelAuto
	tests := slices.Clone(in.Listing.Tests)
	slices.SortFunc(tests, func(a, b Test) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), strings.Compare(a.Project, b.Project), strings.Compare(a.ID, b.ID))
	})
	p := Plan{Args: slices.Clone(in.Args), Reporters: slices.Clone(in.Reporters), Tests: tests,
		Shared: slices.Clone(in.Shared), Mode: in.Mode, Overhead: in.Overhead, Digest: in.Listing.Digest(),
		Notes: slices.Clone(in.Listing.Notes), Output: in.Output}
	costs, known, err := estimate(p.Tests, in.Times, dflt)
	if err != nil {
		return Plan{}, err
	}
	p.Known = known
	if err := p.chooseMode(in); err != nil {
		return Plan{}, err
	}
	if p.Mode == ModeShard || len(p.Tests) == 0 {
		p.Shards = emptyShards(in.Count)
		if len(p.Tests) == 0 {
			p.Notes = append(p.Notes, "the suite lists no test, so every shard runs nothing")
		}
		return p, nil
	}
	best, err := p.arrange(in, level, costs)
	if err != nil {
		return best, err
	}
	best = p.fewest(in, level, costs, best)
	if in.inOrder {
		best.Notes = append(best.Notes, best.uncut()...)
	}
	return best, nil
}

func (p Plan) arrange(in Input, level string, costs map[string]time.Duration) (Plan, error) {
	best, err := p.layout(in, level, costs)
	if err != nil || level != LevelAuto || in.Workers > 1 {
		return best, err
	}
	fine, err := p.layout(in, LevelTest, costs)
	if err == nil && fine.slowest() < best.slowest() {
		return fine, nil
	}
	return best, nil
}

func (p Plan) fewest(in Input, level string, costs map[string]time.Duration, best Plan) Plan {
	want := best.slowest()
	for n := in.Count - 1; n >= 1; n-- {
		fewer := in
		fewer.Count = n
		try, err := p.arrange(fewer, level, costs)
		if err != nil || try.slowest() > want {
			break
		}
		best = try
	}
	return best.padded(in.Count)
}

func (p Plan) padded(count int) Plan {
	used := len(p.Shards)
	if used == count {
		return p
	}
	shards := emptyShards(count)
	copy(shards, p.Shards)
	for i := range shards[:used] {
		shards[i].Count = count
	}
	p.Shards = shards
	return p
}

func emptyShards(n int) []Shard {
	shards := make([]Shard, n)
	for i := range shards {
		shards[i] = Shard{Index: i + 1, Count: n}
	}
	return shards
}

func (p Plan) uncut() []string {
	var total, most time.Duration
	slowest, busy := -1, 0
	for i, s := range p.Shards {
		if len(s.IDs) == 0 {
			continue
		}
		busy++
		total += s.Cost
		if s.Cost > most {
			slowest, most = i, s.Cost
		}
	}
	if busy < 2 || most*time.Duration(busy)*10 <= total*11 {
		return nil
	}
	ids := map[string]bool{}
	for _, id := range p.Shards[slowest].IDs {
		ids[id] = true
	}
	file, n := "", 0
	for _, t := range p.Tests {
		if !ids[t.ID] || slices.Contains(p.Shared, t.Project) {
			continue
		}
		if t.apart || file != "" && file != t.File {
			return nil
		}
		file = t.File
		n++
	}
	if n < 2 {
		return nil
	}
	return []string{fmt.Sprintf("the slowest shard is one file, %s, which stays whole because Playwright runs its tests in order; fullyParallel, or test.describe.configure({ mode: 'parallel' }) in it, would let vtc cut it", file)}
}

func (p Plan) slowest() time.Duration {
	var m time.Duration
	for _, s := range p.Shards {
		m = max(m, s.Cost)
	}
	return m
}

func (p Plan) layout(in Input, level string, costs map[string]time.Duration) (Plan, error) {
	p.Shards = emptyShards(in.Count)
	shared, free := splitShared(p.Tests, in.Shared)
	if in.Workers > 1 && level == LevelAuto {
		level = LevelTest
	}
	pieces := piecesOf(free, costs, level, in.lanesFree())
	bins, lanes, err := p.pack(pieces, in)
	if err != nil {
		return Plan{}, err
	}
	order := make(map[string]int, len(p.Tests))
	for i, t := range p.Tests {
		order[t.ID] = i
	}
	byID := make(map[string]Test, len(p.Tests))
	for _, t := range p.Tests {
		byID[t.ID] = t
	}
	for i, bin := range bins {
		var ids []string
		for _, n := range bin {
			ids = append(ids, pieces[n].ids...)
		}
		if len(ids) > 0 {
			for _, t := range shared {
				ids = append(ids, t.ID)
			}
		}
		slices.SortFunc(ids, func(a, b string) int { return order[a] - order[b] })
		sh := &p.Shards[i]
		sh.IDs = ids
		files := map[string]bool{}
		for _, id := range ids {
			t := byID[id]
			sh.Lines = append(sh.Lines, t.listLine())
			sh.Cost += costs[id]
			files[t.Project+"\x00"+t.File] = true
		}
		sh.Files = len(files)
		if len(ids) > 0 {
			sh.Cost += time.Duration(len(files))*in.Overhead.File + in.Overhead.Worker
		}
		if lanes != nil && len(ids) > 0 {
			sh.Lanes = lanes[i]
			sh.Cost = slices.Max(lanes[i]) + in.Overhead.Worker
			for _, t := range shared {
				sh.Cost += costs[t.ID]
			}
		}
	}
	return p, nil
}

// DefaultLaneFile is what a file costs a worker lane when the default overhead-file is in force: a running worker loads another file in about 10 ms.
const DefaultLaneFile = 50 * time.Millisecond

func (in Input) laneFile() time.Duration {
	if in.Overhead.File == DefaultOverhead.File {
		return DefaultLaneFile
	}
	return in.Overhead.File
}

func (in Input) lanesFree() Input {
	if in.Workers > 1 {
		in.Overhead.File = 0
	}
	return in
}

func (p *Plan) pack(pieces []piece, in Input) ([][]int, [][]time.Duration, error) {
	if in.Workers > 1 {
		projects := map[string]int{}
		for _, t := range in.Listing.Tests {
			if _, ok := projects[t.Project]; !ok {
				projects[t.Project] = len(projects)
			}
		}
		shards, lanes := packLanes(pieces, jobsOf(pieces, projects, in.FullyParallel), in.Count, in.Workers, in.laneFile())
		bins := make([][]int, len(shards))
		for i, s := range shards {
			bins[i] = s.pieces
		}
		p.Method = MethodLanes
		return bins, lanes, nil
	}
	items := make([]partition.Item, len(pieces))
	for i, pc := range pieces {
		items[i] = partition.Item{ID: fmt.Sprintf("%06d", i), Weight: pc.cost}
	}
	budget := partition.Budget{MaxItems: maxCKKItems, MaxNodes: maxCKKNodes}
	if in.Count > maxCKKShards {
		budget.MaxItems = 0
	}
	res, err := partition.Split(items, in.Count, budget)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	p.Method = res.Method
	bins := make([][]int, len(res.Bins))
	for i, bin := range res.Bins {
		for _, id := range bin.IDs {
			n, _ := strconv.Atoi(id)
			bins[i] = append(bins[i], n)
		}
	}
	return bins, nil, nil
}

func (p *Plan) chooseMode(in Input) error {
	if p.Mode != ModeList && p.Mode != ModeGrep && p.Mode != ModeShard {
		return fmt.Errorf("%w: mode %q", ErrInvalidInput, p.Mode)
	}
	if p.Mode == ModeShard {
		p.Reason = "chosen by the caller"
		return nil
	}
	if p.Known == 0 && !in.Narrowed {
		p.Mode, p.Reason = ModeShard, noTimesReason
		return nil
	}
	padded := ""
	for _, t := range p.Tests {
		switch {
		case !t.unlistable:
		case !in.Narrowed:
			p.Mode, p.Reason = ModeShard, "a test ("+t.ID+") has a title that holds › or a line break, or has a blank end, which a test list cannot name, so Playwright's own --shard i/k splits the suite; rename it to balance by time"
			return nil
		case t.padded:
			padded = t.ID
		default:
			return fmt.Errorf("%w: %s cannot be named in a test list (a title or path holds › or a line break, or is empty): rename it", ErrInvalidInput, t.ID)
		}
	}
	if padded != "" && p.Mode == ModeList {
		p.Mode = ModeGrep
		p.Notes = append(p.Notes, "a test ("+padded+") has a title with a blank end, which a test list cannot name, so each shard selects its tests by an anchored --grep")
	}
	if p.Mode == ModeGrep {
		for _, a := range in.Args {
			if n, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "="); strings.HasPrefix(a, "-") && (n == "grep" || n == "g") {
				return fmt.Errorf("%w: --grep in the arguments conflicts with the --grep that selects a shard on this Playwright version", ErrInvalidInput)
			}
		}
		if len(grepOf(p.Tests)) > maxGrep {
			p.Mode, p.Reason = ModeShard, "the --grep that lists every test is longer than a command line allows, so Playwright's own --shard i/k splits the suite"
		}
	}
	return nil
}

func splitShared(tests []Test, shared []string) ([]Test, []Test) {
	var a, b []Test
	for _, t := range tests {
		if slices.Contains(shared, t.Project) {
			a = append(a, t)
		} else {
			b = append(b, t)
		}
	}
	return a, b
}

func levelOf(level string) (string, error) {
	switch level {
	case "":
		return LevelAuto, nil
	case LevelAuto, LevelFile, LevelTest:
		return level, nil
	}
	return "", fmt.Errorf("%w: level %q", ErrInvalidInput, level)
}

func checkReporters(reporters []string) error {
	for _, reporter := range reporters {
		if reporter == "" || strings.Contains(reporter, ",") || strings.ContainsAny(reporter, "\r\n") {
			return fmt.Errorf("%w: reporter %q", ErrInvalidInput, reporter)
		}
	}
	return nil
}

func estimate(tests []Test, times Times, dflt time.Duration) (map[string]time.Duration, int, error) {
	byFile := map[string][]time.Duration{}
	known := 0
	for _, t := range tests {
		d, ok := times[t.ID]
		if !ok {
			continue
		}
		if d < 0 {
			return nil, 0, fmt.Errorf("%w: negative duration for %s", ErrInvalidInput, t.ID)
		}
		known++
		key := t.Project + "\x00" + t.File
		byFile[key] = append(byFile[key], d)
	}
	costs := make(map[string]time.Duration, len(tests))
	for _, t := range tests {
		if d, ok := times[t.ID]; ok {
			costs[t.ID] = d
			continue
		}
		if sib := byFile[t.Project+"\x00"+t.File]; len(sib) > 0 {
			costs[t.ID] = median(slices.Clone(sib))
			continue
		}
		costs[t.ID] = dflt
	}
	for _, t := range tests {
		costs[t.ID] *= time.Duration(max(1, t.Repeat))
	}
	return costs, known, nil
}

func median(known []time.Duration) time.Duration {
	slices.Sort(known)
	mid := len(known) / 2
	if len(known)%2 == 1 {
		return known[mid]
	}
	return known[mid-1] + (known[mid]-known[mid-1])/2
}

func piecesOf(tests []Test, costs map[string]time.Duration, level string, in Input) []piece {
	var files []string
	byFile := map[string][]Test{}
	for _, t := range tests {
		key := t.File + "\x00" + t.Project
		if _, ok := byFile[key]; !ok {
			files = append(files, key)
		}
		byFile[key] = append(byFile[key], t)
	}
	slices.Sort(files)
	atoms := func(ts []Test) []piece {
		var out []piece
		at := map[string]int{}
		for _, t := range ts {
			group := t.Group
			apart := in.inOrder && t.apart
			switch {
			case apart:
				group = t.unit
			case in.inOrder:
				group = t.Project + "\x00" + t.File
			}
			if group == "" {
				out = append(out, piece{key: t.ID, project: t.Project, file: t.File, ids: []string{t.ID}, cost: costs[t.ID], apart: apart})
				continue
			}
			i, ok := at[group]
			if !ok {
				i = len(out)
				at[group] = i
				out = append(out, piece{key: group, project: t.Project, file: t.File, apart: apart})
			}
			out[i].ids = append(out[i].ids, t.ID)
			out[i].cost += costs[t.ID]
		}
		return out
	}
	whole := func(ts []Test) piece {
		pc := piece{key: ts[0].File + "\x00" + ts[0].Project, project: ts[0].Project, file: ts[0].File}
		for _, t := range ts {
			pc.ids = append(pc.ids, t.ID)
			pc.cost += costs[t.ID]
		}
		return pc
	}
	var total time.Duration
	var out []piece
	for _, f := range files {
		pc := whole(byFile[f])
		total += pc.cost + in.Overhead.File
		out = append(out, pc)
	}
	target := total / time.Duration(in.Count*max(1, in.Workers))
	var final []piece
	for i, f := range files {
		cut := level == LevelTest || level == LevelAuto && out[i].cost+in.Overhead.File > target
		if level == LevelFile || !cut {
			final = append(final, out[i])
			continue
		}
		final = append(final, atoms(byFile[f])...)
	}
	for i := range final {
		final[i].cost += in.Overhead.File
	}
	return final
}

// Select writes the shard's test list when the plan uses --test-list and returns the npx argv.
// It returns no argv for a shard that runs nothing; ModeShard returns npx playwright test --shard index/count.
func (p Plan) Select(index int, listPath string) ([]string, error) {
	argv, err := p.Command(index, listPath)
	if err != nil || argv == nil || p.Mode != ModeList {
		return argv, err
	}
	shard := p.Shards[index-1]
	if err := WriteList(listPath, shard.Lines); err != nil {
		return nil, err
	}
	return argv, nil
}

// Command returns the npx argv of a shard without writing anything; a ModeList argv names listPath, which the caller must fill with the shard's Lines.
// It returns no argv for a shard that runs nothing.
func (p Plan) Command(index int, listPath string) ([]string, error) {
	if index < 1 || index > len(p.Shards) {
		return nil, fmt.Errorf("%w: shard %d", ErrInvalidInput, index)
	}
	shard := p.Shards[index-1]
	args := []string{"npx", "playwright", "test"}
	switch {
	case p.Mode == ModeShard:
		args = append(args, "--shard", fmt.Sprintf("%d/%d", shard.Index, shard.Count))
	case len(shard.IDs) == 0:
		return nil, nil
	case p.Mode == ModeList:
		if listPath == "" {
			return nil, fmt.Errorf("%w: empty test list path", ErrInvalidInput)
		}
		args = append(args, "--test-list", listPath)
	default:
		byID := make(map[string]Test, len(p.Tests))
		for _, t := range p.Tests {
			byID[t.ID] = t
		}
		picked := make([]Test, len(shard.IDs))
		for i, id := range shard.IDs {
			picked[i] = byID[id]
		}
		args = append(args, "--grep", grepOf(picked))
	}
	flag := "json"
	if len(p.Reporters) > 0 {
		flag += "," + strings.Join(p.Reporters, ",")
	}
	args = append(append(args, "--reporter="+flag), p.Args...)
	if p.Output != "" && p.busy() > 1 {
		args = append(args, fmt.Sprintf("--output=%s/shard-%d", p.Output, index))
	}
	return args, nil
}

func (p Plan) busy() int {
	if p.Mode == ModeShard {
		return len(p.Shards)
	}
	n := 0
	for _, s := range p.Shards {
		if len(s.IDs) > 0 {
			n++
		}
	}
	return n
}

func grepOf(tests []Test) string {
	alts := make([]string, len(tests))
	for i, t := range tests {
		parts := append([]string{t.Project, t.File}, strings.Split(t.Title, Sep)...)
		for j, part := range parts {
			parts[j] = escapeRegexp(part)
		}
		alts[i] = strings.Join(parts, " ")
	}
	return `/^(?:` + strings.Join(alts, "|") + `)(?: @\S+)*$/`
}

func escapeRegexp(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\^$.*+?()[]{}|/`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
