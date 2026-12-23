// Package port declares what the core needs from outside: step sources, an executor, reporters, a run store, a clock and the repository state.
package port

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/versatile-sh/vtc/schema"
)

// ErrNotFound is returned when a run, a gate or a task does not exist.
var ErrNotFound = errors.New("not found")

// ErrInvalid is returned when a configuration or an argument breaks a rule; the message names the fix.
var ErrInvalid = errors.New("invalid")

// Clock returns the current time; the composition root passes time.Now, tests pass a fake.
type Clock func() time.Time

// IsolateWorktree runs a step in a fresh detached git worktree of HEAD.
const IsolateWorktree = "worktree"

// Step is one unit of a gate, run through sh in Dir; Inputs and Select say what reaches it, Split shards it, SplitOf, Splitter and
// Estimate mark a shard.
type Step struct {
	ID       string
	Run      []string
	Dir      string
	Env      map[string]string
	Needs    []string
	Locks    []string
	Timeout  time.Duration
	Isolate  string
	Inputs   []string
	Select   *Select
	Split    *Split
	SplitOf  string
	Splitter string
	Estimate time.Duration
}

// Select names the selector that maps changed files to the units of a step, with the selector's own options.
type Select struct {
	By      string
	Options map[string][]string
}

// SelectRequest is one step, the project root, the changed files relative to it and the Base they changed since (empty when
// unknown); Strict maps a file only to a unit whose own folder, testdata or embeds hold it, and answers All for any other.
type SelectRequest struct {
	Step    Step
	Root    string
	Changed []string
	Base    string
	Strict  bool
}

// Selection is what a selector answers: All, or the affected Units (none: unaffected), the Others left out, Reason in words, Tests
// that narrow a unit (none: compile only) and Selector, the engine that answered when it earns trust of its own.
type Selection struct {
	All      bool
	Units    []string
	Others   []string
	Reason   string
	Tests    map[string][]string
	Selector string
}

// Selector maps changed files to the units of a step they reach; it answers All whenever it cannot be sure.
// An error is returned only for a configuration that breaks a rule, wrapping ErrInvalid.
type Selector interface {
	Select(ctx context.Context, req SelectRequest) (Selection, error)
}

// Changes is what changed since a revision: the merge base and the changed paths, relative to the project root.
// Unknown, when set, says why the changed files cannot be known, and every step is then affected.
type Changes struct {
	Base    string
	Files   []string
	Unknown string
}

// Split is how a step is sharded: the splitter's name, one of Target or Shards, and the splitter's own options.
type Split struct {
	By      string
	Target  time.Duration
	Shards  int
	Options map[string][]string
}

// SplitRequest is one split step to plan: recorded times, learned overhead, the jobs as Fallback, the Previous Layout, OneMachine
// when its shards would share this machine, WarmBuild when a run of this module already filled the go build cache, Overlap as overlap: true and Debug as debug: true in its options; Only and OnlyTests narrow it; for Check, Cut and Units hold its cut and universe.
type SplitRequest struct {
	Overhead   time.Duration
	Step       Step
	Root       string
	Times      map[string]time.Duration
	Fallback   int
	OneMachine bool
	WarmBuild  bool
	Overlap    bool
	Debug      bool
	Cut        []string
	Only       []string
	OnlyTests  map[string][]string
	Units      Units
	Previous   [][]string
}

// Units is the universe of a split step, listed once when the step became ready: every unit, and the parts listed
// for each unit cut further.
type Units struct {
	All   []string
	Parts map[string][]string
}

// Shard is one command list of a split plan with its estimated time; Units are the units it runs, empty when only known at run time.
type Shard struct {
	Run      []string
	Estimate time.Duration
	Units    []string
}

// SplitPlan is the shards of a split step; Balanced is false when no recorded time guided it, Note says why, Cut and Units go
// back to Check, Whole marks the unsplit command, Layout (each shard's units, tests included) goes to the next plan, Clear is removed first, Results is a second place for the results, and Merge joins the shards' reports.
type SplitPlan struct {
	Shards   []Shard
	Balanced bool
	Note     string
	Cut      []string
	Units    Units
	Whole    bool
	Layout   [][]string
	Clear    []string
	Results  string
	Merge    Merge
}

// Merge is the config whose reporters write the reports of all shards of a split once they ended, and the Files they write; empty without any.
type Merge struct {
	Config string
	Files  []string
}

// TestResult is one test or package a shard ran and how it ended; Package is the package it belongs to, and Cached
// marks a package result replayed from the test tool's cache rather than run.
type TestResult struct {
	Name    string
	Result  string
	Package string
	Cached  bool
}

// ShardResults is what a shard's results file holds: unit times, test results, package results, Flaky, the tests that failed beside extra
// packages or in a package cut by test and passed when the runner ran their package again, how being the Result, and Way, nil for one process per package.
type ShardResults struct {
	Times    map[string]time.Duration
	Tests    []TestResult
	Packages []TestResult
	Flaky    []TestResult
	Way      *Way
}

// Way is how a runner cut packages by test into processes of its own: the time it expected from its records without a cut and with it, the
// time the tests took, and when they began.
type Way struct {
	Plain    time.Duration
	Expected time.Duration
	Took     time.Duration
	Began    time.Time
	Cut      []CutPackage
}

// CutPackage is a package that ran in Processes, and the time its last run took by the records.
type CutPackage struct {
	Name      string
	Processes int
	Recorded  time.Duration
}

// Splitter turns a split step into shards that finish together, reads back what each shard ran and checks that
// every unit ran once; each command it returns writes machine-readable results to $VTC_RESULTS.
type Splitter interface {
	Whole(step Step) ([]string, error)
	Plan(ctx context.Context, req SplitRequest) (SplitPlan, error)
	Verify(ctx context.Context, req SplitRequest) (SplitPlan, error)
	Read(results io.Reader, log io.Writer) (ShardResults, error)
	Check(ctx context.Context, req SplitRequest, ran []ShardResults) error
}

// SourceOptions names the nested tasks whose commands become steps, and those whose commands do not chain.
type SourceOptions struct {
	Expand      []string
	Independent []string
}

// Gate is a named list of steps in file order; Always reaches every step, Trust is the streak a selection needs, and
// IgnoreEnv and Tools shape the inputs digest.
type Gate struct {
	Name      string
	Steps     []Step
	Always    []string
	Trust     int
	IgnoreEnv []string
	Tools     []string
}

// Config is a whole configuration file, whatever its format: its gates in file order, NoAffected (affected: false),
// NoFailureFirst (failure-first: false) and the run Budget the file sets.
type Config struct {
	Gates          []Gate
	NoAffected     bool
	NoFailureFirst bool
	Budget         Budget
}

// Budget is the CPU and memory budget of a configuration file as written ("8", "4G"): empty is not set, "0" is no limit.
type Budget struct {
	CPUs string
	Mem  string
}

// ConfigFormat reads and writes one configuration file format into Config; File is the name it has at the project root.
type ConfigFormat interface {
	File() string
	Parse(path string, data []byte) (Config, error)
	Encode(cfg Config) ([]byte, error)
	Starter() []byte
}

// StepSource turns a foreign task runner into a gate; arg names what to read, for example a task name.
type StepSource interface {
	Gate(ctx context.Context, root, arg string, opts SourceOptions) (Gate, error)
}

// Invocation is one step to execute, with the absolute paths it runs in and writes to; Gentle interrupts a stopped command before killing it,
// and Kill, when set, ends that wait as it closes.
type Invocation struct {
	Step    Step
	Dir     string
	Log     string
	TmpDir  string
	Results string
	Hold    *os.File
	Shared  bool

	InheritTmp bool
	AsWritten  bool
	State      string
	Beside     bool
	Gentle     bool
	Kill       <-chan struct{}
}

// Outcome is how one execution ended and what the kernel accounted for it; Signal is the number of the one that ended a failed command, or 0.
type Outcome struct {
	Status     schema.Status
	ExitCode   int
	Signal     int
	UserCPU    time.Duration
	SystemCPU  time.Duration
	PeakRSSKiB int64
	Reason     string
}

// Executor runs one step to its end; ctx cancellation stops it and it reports cancelled.
type Executor interface {
	Execute(ctx context.Context, inv Invocation) Outcome
}

// Wave is a set of steps whose needs are all in earlier waves.
type Wave struct {
	Steps []Step
}

// Row is one line of a comparison of two runs; Detail says what was compared beyond the status.
type Row struct {
	ID     string
	Same   bool
	Reason string
	Detail string
}

// Comparison is the parity verdict of two runs, step by step; Notes say what was accepted or not compared.
type Comparison struct {
	A, B  string
	Rows  []Row
	Notes []string
}

// SplitSummary is how one split step was sharded: shard count, slowest and fastest estimate, the ideal (every
// estimate summed over the shard count) and balance.
type SplitSummary struct {
	ID       string
	Splitter string
	Shards   int
	Max      time.Duration
	Min      time.Duration
	Ideal    time.Duration
	Balanced bool
	Note     string
}

// ShardView is one shard of an expanded split step as a plan shows it: its estimate and the units it runs.
type ShardView struct {
	ID       string
	SplitOf  string
	Estimate time.Duration
	Units    []string
}

// PlanView is what vtc plan shows: the waves of the expanded gate, how each split step was sharded and, with --affected, the selection.
type PlanView struct {
	Gate      string
	Waves     []Wave
	Splits    []SplitSummary
	Shards    []ShardView
	Selection *schema.Selection
}

// Reporter renders a run, a plan and a comparison.
type Reporter interface {
	Run(w io.Writer, dir RunDir, r schema.Report) error
	Plan(w io.Writer, p PlanView) error
	Compare(w io.Writer, c Comparison) error
}

// Store keeps run records: Create reserves a new run directory that is never reused.
type Store interface {
	Create(name string) (RunDir, error)
	Save(dir RunDir, r schema.Report) error
	Load(ref string) (schema.Report, RunDir, error)
	Latest() (schema.Report, RunDir, error)
}

// RunDir is the directory of one run and the paths of its files.
type RunDir struct {
	Name string
	Path string
}

// Repo reads the state of the repository a run starts in; ok is false outside a repository.
type Repo interface {
	Head(ctx context.Context, dir string) (git schema.Git, ok bool)
	IsRepo(ctx context.Context, dir string) bool
	AddWorktree(ctx context.Context, dir, path string) error
	RemoveWorktree(ctx context.Context, dir, path string) error
	Changes(ctx context.Context, dir, since string) (Changes, error)
}
