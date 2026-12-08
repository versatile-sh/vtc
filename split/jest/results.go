package jest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/timing"
)

// Test statuses of a Jest assertion result.
const (
	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusPending = "pending"
	StatusTodo    = "todo"
)

// TestResult is one test of a file: its full name, its status and its duration when Jest reported one.
type TestResult struct {
	Name     string
	Status   string
	Duration time.Duration
	Timed    bool
}

// FileResult is one test file in a Jest report: its path, status, run window in Unix milliseconds and tests.
type FileResult struct {
	Path    string
	Status  string
	Start   int64
	End     int64
	Message string
	Tests   []TestResult
}

// Duration is the time Jest spent on the file: perfStats when present, otherwise end minus start.
func (f FileResult) Duration() time.Duration {
	return time.Duration(f.End-f.Start) * time.Millisecond
}

// Results is one Jest --json document: its files in report order.
type Results struct {
	Start int64
	Files []FileResult
}

type rawReport struct {
	StartTime   int64 `json:"startTime"`
	TestResults []struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		Message   string `json:"message"`
		StartTime int64  `json:"startTime"`
		EndTime   int64  `json:"endTime"`
		PerfStats *struct {
			Start int64 `json:"start"`
			End   int64 `json:"end"`
		} `json:"perfStats"`
		AssertionResults []struct {
			FullName string   `json:"fullName"`
			Status   string   `json:"status"`
			Duration *float64 `json:"duration"`
		} `json:"assertionResults"`
	} `json:"testResults"`
}

// ParseResults reads a Jest --json document; file paths are made relative to dir when they lie under it.
func ParseResults(dir string, raw []byte) (Results, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Results{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	var rep rawReport
	start := bytes.IndexByte(raw, '{')
	if start < 0 {
		return Results{}, fmt.Errorf("%w: jest json report", ErrInvalidInput)
	}
	if err := json.NewDecoder(bytes.NewReader(raw[start:])).Decode(&rep); err != nil || rep.TestResults == nil {
		return Results{}, fmt.Errorf("%w: jest json report", ErrInvalidInput)
	}
	out := Results{Start: rep.StartTime}
	for _, tr := range rep.TestResults {
		f := FileResult{Path: relative(abs, tr.Name), Status: tr.Status, Start: tr.StartTime, End: tr.EndTime, Message: tr.Message}
		if tr.PerfStats != nil && tr.PerfStats.End > tr.PerfStats.Start {
			f.Start, f.End = tr.PerfStats.Start, tr.PerfStats.End
		}
		if f.End < f.Start {
			return Results{}, fmt.Errorf("%w: %s ends before it starts", ErrInvalidInput, f.Path)
		}
		for _, a := range tr.AssertionResults {
			t := TestResult{Name: a.FullName, Status: a.Status}
			if a.Duration != nil && *a.Duration >= 0 {
				t.Duration = time.Duration(math.Round(*a.Duration * float64(time.Millisecond)))
				t.Timed = true
			}
			f.Tests = append(f.Tests, t)
		}
		out.Files = append(out.Files, f)
	}
	return out, nil
}

// TestID is the unit id of a test inside a file.
func TestID(file, name string) string { return file + Sep + name }

// Timings turns reports into one timing run: a unit per file (summed over reports) and, with tests set, per timed test.
// A file whose test names repeat has no test units; a file passes unless its status is failed.
func Timings(at time.Time, tests bool, reports ...Results) timing.Run {
	files := map[string]*timing.Result{}
	cases := map[string]*timing.Result{}
	names := map[string]map[string]int{}
	for _, rep := range reports {
		for _, f := range rep.Files {
			r := files[f.Path]
			if r == nil {
				r = &timing.Result{Unit: f.Path, Pass: true}
				files[f.Path] = r
			}
			r.Milliseconds += f.Duration().Milliseconds()
			r.Pass = r.Pass && f.Status != StatusFailed
			if names[f.Path] == nil {
				names[f.Path] = map[string]int{}
			}
			for _, t := range f.Tests {
				if t.Status == StatusPending {
					continue
				}
				names[f.Path][t.Name]++
				if tests && t.Timed {
					id := TestID(f.Path, t.Name)
					c := cases[id]
					if c == nil {
						c = &timing.Result{Unit: id}
						cases[id] = c
					}
					c.Milliseconds = t.Duration.Milliseconds()
					c.Pass = t.Status == StatusPassed
				}
			}
		}
	}
	run := timing.Run{At: at}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		run.Units = append(run.Units, *files[path])
	}
	for _, id := range slices.Sorted(maps.Keys(cases)) {
		run.Units = append(run.Units, *cases[id])
	}
	if tests {
		run.Units = slices.DeleteFunc(run.Units, func(u timing.Result) bool {
			file, name, ok := splitID(u.Unit)
			return ok && names[file][name] > 1
		})
	}
	return run
}

func splitID(id string) (string, string, bool) {
	return strings.Cut(id, Sep)
}
