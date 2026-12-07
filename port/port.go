// Package port declares what the gate needs from outside: step sources, an executor, reporters, a run store, a clock and the repository state.
package port

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/versatile-sh/gate-engine/schema"
)

// ErrNotFound is returned when a run, a gate or a task does not exist.
var ErrNotFound = errors.New("not found")

// ErrInvalid is returned when a configuration or an argument breaks a rule; the message names the fix.
var ErrInvalid = errors.New("invalid")

// Clock returns the current time; the composition root passes time.Now, tests pass a fake.
type Clock func() time.Time

// Step is one unit of a gate: commands run in order through sh, in Dir relative to the project root.
type Step struct {
	ID      string
	Run     []string
	Dir     string
	Env     map[string]string
	Needs   []string
	Locks   []string
	Timeout time.Duration
}

// Gate is a named list of steps, in file order.
type Gate struct {
	Name  string
	Steps []Step
}

// Config is a whole gate.yml: its gates in file order.
type Config struct {
	Gates []Gate
}

// StepSource turns a foreign task runner into a gate; arg names what to read, for example a task name.
type StepSource interface {
	Gate(ctx context.Context, root, arg string) (Gate, error)
}

// Invocation is one step to execute, with the absolute paths it runs in and writes to.
type Invocation struct {
	Step   Step
	Dir    string
	Log    string
	TmpDir string
}

// Outcome is how one execution ended and what the kernel accounted for it.
type Outcome struct {
	Status     schema.Status
	ExitCode   int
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

// Row is one line of a comparison of two runs.
type Row struct {
	ID     string
	Same   bool
	Reason string
}

// Comparison is the parity verdict of two runs, step by step.
type Comparison struct {
	A, B string
	Rows []Row
}

// Reporter renders a run, a plan and a comparison.
type Reporter interface {
	Run(w io.Writer, dir RunDir, r schema.Report) error
	Plan(w io.Writer, gate string, waves []Wave) error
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
}
