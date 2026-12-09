// Package schema holds the run record every layer shares: the versioned report.json written for each shinsoku run.
package schema

import "time"

// Version is the version of the report.json schema; it changes only when a field changes meaning or disappears.
const Version = 1

// Status is the outcome of one step or of a whole run.
type Status string

// The step and run statuses.
const (
	StatusPassed     Status = "passed"
	StatusFailed     Status = "failed"
	StatusSkipped    Status = "skipped"
	StatusTimedOut   Status = "timed-out"
	StatusCancelled  Status = "cancelled"
	StatusUnaffected Status = "unaffected"
)

// Mode says how the steps of a run were scheduled.
type Mode string

// The scheduling modes.
const (
	ModeParallel Mode = "parallel"
	ModeSerial   Mode = "serial"
)

// NoExit is the exit code of a step that never started or was ended by a signal.
const NoExit = -1

// Git is the state of the repository a run started in; Tree hashes every tracked and untracked, not ignored file and
// every ignored Go file, and EndTree hashes the same set again when the steps have ended; TreeError says why a hash could not be made.
type Git struct {
	Head      string `json:"head"`
	Dirty     bool   `json:"dirty"`
	Tree      string `json:"tree,omitempty"`
	EndTree   string `json:"end_tree,omitempty"`
	TreeError string `json:"tree_error,omitempty"`
}

// Unhashable starts the EndTree of a run whose tree could not be hashed when its steps ended.
const Unhashable = "unhashable: "

// Report is report.json: one shinsoku run and every step it scheduled; Status is empty while the run has not finished.
// Inputs hashes the go toolchain, the go env keys that change results and the env of every step.
type Report struct {
	Schema       int        `json:"schema"`
	Tool         string     `json:"tool"`
	Version      string     `json:"version"`
	Name         string     `json:"name"`
	Gate         string     `json:"gate"`
	Label        string     `json:"label,omitempty"`
	Git          *Git       `json:"git"`
	Inputs       string     `json:"inputs,omitempty"`
	Mode         Mode       `json:"mode"`
	Jobs         int        `json:"jobs"`
	HostCPUs     int        `json:"host_cpus"`
	Start        time.Time  `json:"start"`
	WallMS       int64      `json:"wall_ms"`
	Status       Status     `json:"status,omitempty"`
	Selection    *Selection `json:"selection,omitempty"`
	Order        string     `json:"order,omitempty"`
	FirstFailure *Failure   `json:"first_failure,omitempty"`
	Steps        []StepRun  `json:"steps"`
}

// OrderFailureFirst is the Report.Order of a run that started its ready steps by what failed in the recent records.
const OrderFailureFirst = "failure-first"

// Failure is the first step or shard that failed in a run: its id and how long after the run started it ended.
type Failure struct {
	ID   string `json:"id"`
	AtMS int64  `json:"at_ms"`
}

// StepRun is the record of one step: what ran, how it ended and what the kernel accounted for it.
// Stopped marks a step skipped because the run stopped; Whole is the unsplit command of a split step's part.
type StepRun struct {
	ID            string   `json:"id"`
	Run           []string `json:"run"`
	Dir           string   `json:"dir,omitempty"`
	Needs         []string `json:"needs,omitempty"`
	Locks         []string `json:"locks,omitempty"`
	Status        Status   `json:"status"`
	Reason        string   `json:"reason,omitempty"`
	ExitCode      int      `json:"exit_code"`
	StartOffsetMS int64    `json:"start_offset_ms"`
	WallMS        int64    `json:"wall_ms"`
	UserCPUMS     int64    `json:"user_cpu_ms"`
	SystemCPUMS   int64    `json:"system_cpu_ms"`
	PeakRSSKiB    int64    `json:"peak_rss_kib"`
	Log           string   `json:"log,omitempty"`
	Isolate       string   `json:"isolate,omitempty"`
	Worktree      string   `json:"worktree,omitempty"`
	SplitOf       string   `json:"split_of,omitempty"`
	Splitter      string   `json:"splitter,omitempty"`
	EstimateMS    int64    `json:"estimate_ms,omitempty"`
	Results       string   `json:"results,omitempty"`
	Stopped       bool     `json:"stopped,omitempty"`
	Whole         []string `json:"whole,omitempty"`
	ReusedFrom    string   `json:"reused_from,omitempty"`
}

// Passed reports whether every step of the run passed.
func (r Report) Passed() bool {
	return r.Status == StatusPassed
}

// Succeeded reports whether the run exits 0: every step that ran passed, or nothing ran because nothing was affected.
func (r Report) Succeeded() bool {
	return r.Status == StatusPassed || r.Status == StatusUnaffected
}
