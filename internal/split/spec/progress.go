package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ProgressName and ProgressVersion name the format of a progress file, on its first line.
const (
	ProgressName    = "vtc.spec.progress"
	ProgressVersion = 1
)

// ProgressEnv is the variable that tells the command of a shard which progress file to append to.
const ProgressEnv = "VTC_SPEC_PROGRESS"

const (
	progressRunning = "running"
	progressPassed  = "passed"
	progressFailed  = "failed"
	progressFlaky   = "flaky"
	progressSkipped = "skipped"
	progressNotRun  = "not_run"
	progressSpec    = "spec"
)

// ProgressLine is one line of a progress file: Type is start, spec or end, Shard counts from 1, Status is how a spec or the shard stands,
// Tests is absent while a spec runs and when it failed with no test to name, and FromAttempt is set for a spec that did not run again.
type ProgressLine struct {
	Schema      string         `json:"schema,omitempty"`
	Type        string         `json:"type"`
	At          time.Time      `json:"at"`
	Runner      string         `json:"runner,omitempty"`
	Shard       int            `json:"shard,omitempty"`
	Shards      int            `json:"shards,omitempty"`
	Specs       *int           `json:"specs,omitempty"`
	Spec        string         `json:"spec,omitempty"`
	Status      string         `json:"status,omitempty"`
	MS          *int64         `json:"duration_ms,omitempty"`
	Tests       []ProgressTest `json:"tests,omitzero"`
	FromAttempt int            `json:"from_attempt,omitempty"`
}

// ProgressTest is one test of a spec that ended: Status is passed, failed, flaky, skipped or not_run, and Retries is absent when the
// runner does not tell its attempts.
type ProgressTest struct {
	Title   []string `json:"title"`
	Status  string   `json:"status"`
	MS      *int64   `json:"duration_ms,omitempty"`
	Retries *int     `json:"retries,omitempty"`
}

// ProgressStart is the first line of the progress file of shard, counted from 0, which was given that many specs.
func ProgressStart(at time.Time, splitter string, shard, of, specs int) ProgressLine {
	return ProgressLine{Schema: fmt.Sprintf("%s/%d", ProgressName, ProgressVersion), Type: "start", At: at.UTC(), Runner: splitter, Shard: shard + 1, Shards: of, Specs: &specs}
}

// ProgressRunning is the line of a spec that starts.
func ProgressRunning(at time.Time, path string) ProgressLine {
	return ProgressLine{Type: progressSpec, At: at.UTC(), Spec: path, Status: progressRunning}
}

// ProgressEnd is the last line of the progress file of a shard.
func ProgressEnd(at time.Time, passed bool) ProgressLine {
	line := ProgressLine{Type: "end", At: at.UTC(), Status: progressFailed}
	if passed {
		line.Status = progressPassed
	}
	return line
}

// Progress is the line of the spec once it ended.
func (s SpecResult) Progress(at time.Time) ProgressLine {
	line := ProgressLine{Type: progressSpec, At: at.UTC(), Spec: s.Path, Status: progressPassed, MS: s.MS, Tests: make([]ProgressTest, len(s.Tests)), FromAttempt: s.FromAttempt}
	if s.Failed() {
		line.Status = progressFailed
	}
	for i, t := range s.Tests {
		one := ProgressTest{Title: t.Title, Status: t.progress(), MS: t.MS}
		if len(one.Title) == 0 {
			one.Title = []string{t.Name}
		}
		if n := len(t.Attempts) - 1; n >= 0 {
			one.Retries = &n
		}
		line.Tests[i] = one
	}
	if line.Status == progressFailed && len(line.Tests) == 0 {
		line.Tests = nil
	}
	return line
}

func (t TestResult) progress() string {
	switch {
	case t.Result == Fail:
		return progressFailed
	case t.Result == Skip && t.State == "skipped":
		return progressNotRun
	case t.Result == Skip:
		return progressSkipped
	case t.Flaky():
		return progressFlaky
	}
	return progressPassed
}

const maxProgress = 1 << 20

// Tell appends the lines to the progress file at path, each with one write; a line of a MiB or more goes without its tests.
func Tell(path string, lines ...ProgressLine) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for _, l := range lines {
		data, err := json.Marshal(l)
		if err == nil && len(data) >= maxProgress {
			l.Tests = nil
			data, err = json.Marshal(l)
		}
		if err == nil {
			_, err = f.Write(append(data, '\n'))
		}
		if err != nil {
			return errors.Join(err, f.Close())
		}
	}
	return f.Close()
}

// Untold returns the last line of each given spec that has none in told, the progress file of a shard that ended with these results: a
// spec with no result is failed when it had started, and not_run when nothing says so or the results name it as not run.
func (r Results) Untold(told []byte, at time.Time, given []string) []ProgressLine {
	status := map[string]string{}
	for raw := range bytes.Lines(told) {
		var l ProgressLine
		if json.Unmarshal(raw, &l) == nil && l.Type == progressSpec {
			status[l.Spec] = l.Status
		}
	}
	var out []ProgressLine
	for _, path := range given {
		if st := status[path]; st != "" && st != progressRunning {
			continue
		}
		line := ProgressLine{Type: progressSpec, At: at.UTC(), Spec: path, Status: progressNotRun}
		if status[path] == progressRunning && (r.NotRun == nil || !slices.Contains(r.NotRun.Specs, path)) {
			line.Status = progressFailed
		}
		if i := slices.IndexFunc(r.Specs, func(s SpecResult) bool { return s.Path == path }); i >= 0 {
			line = r.Specs[i].Progress(at)
		}
		out = append(out, line)
	}
	return out
}
