package ui

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/schema"
)

const (
	maxExcerpt = 40
	maxLog     = 256 << 10
	maxLines   = 400
)

// TestRun is one test of a step as its go test -json stream shows it: outcome, time, subtests and the output of a failure.
type TestRun struct {
	Name      string    `json:"name"`
	Package   string    `json:"package"`
	Outcome   string    `json:"outcome"`
	ElapsedMS int64     `json:"elapsed_ms"`
	At        time.Time `json:"at"`
	Subtests  int       `json:"subtests"`
	Timeout   bool      `json:"timeout"`
	Excerpt   []string  `json:"excerpt,omitempty"`
}

// LogLine is one line of a step's story: when, what and about which test.
type LogLine struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Test   string    `json:"test"`
}

// StepDetail is what the files of one step hold: its tests, the failures first, a short story and the tail of its log.
type StepDetail struct {
	Step     string    `json:"step"`
	Tests    []TestRun `json:"tests"`
	Failures []TestRun `json:"failures"`
	Story    []LogLine `json:"story"`
	Log      string    `json:"log"`
	LogTrunc bool      `json:"log_truncated"`
}

var errNoStep = errors.New("no such step")

func stepFiles(root, record, step string) (results, log string, err error) {
	if !runrec.ValidName(record) {
		return "", "", errNoStep
	}
	dir := filepath.Join(root, record)
	var rep schema.Report
	if err := readJSON(filepath.Join(dir, "report.json"), &rep); err != nil {
		return "", "", err
	}
	for _, s := range rep.Steps {
		if s.ID != step && (step != "" || len(rep.Steps) != 1) {
			continue
		}
		local := func(p string) string {
			if p == "" || !filepath.IsLocal(p) {
				return ""
			}
			return filepath.Join(dir, p)
		}
		return local(s.Results), local(s.Log), nil
	}
	return "", "", errNoStep
}

type event struct {
	Time    time.Time
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

// Step reads the results stream and log of one step of a run record under root.
func Step(root, record, step string) (StepDetail, error) {
	results, logPath, err := stepFiles(root, record, step)
	if err != nil {
		return StepDetail{}, err
	}
	d := StepDetail{Step: step, Tests: []TestRun{}, Failures: []TestRun{}, Story: []LogLine{}}
	if results != "" {
		if f, err := os.Open(filepath.Clean(results)); err == nil {
			d.parse(f)
			_ = f.Close()
		}
	}
	if logPath != "" {
		if f, err := os.Open(filepath.Clean(logPath)); err == nil {
			if fi, err := f.Stat(); err == nil && fi.Size() > maxLog {
				_, _ = f.Seek(fi.Size()-maxLog, io.SeekStart)
				d.LogTrunc = true
			}
			data, _ := io.ReadAll(io.LimitReader(f, maxLog))
			d.Log = string(data)
			_ = f.Close()
		}
	}
	return d, nil
}

func (d *StepDetail) parse(r io.Reader) {
	type acc struct {
		run    TestRun
		output []string
	}
	tests := map[string]*acc{}
	var order []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Test == "" {
			continue
		}
		key := e.Package + " " + e.Test
		a, ok := tests[key]
		if !ok {
			a = &acc{run: TestRun{Name: e.Test, Package: e.Package, At: e.Time}}
			tests[key] = a
			order = append(order, key)
		}
		switch e.Action {
		case "output":
			line := strings.TrimRight(e.Output, "\n")
			if strings.HasPrefix(strings.TrimSpace(line), "=== ") || strings.HasPrefix(strings.TrimSpace(line), "--- PASS") {
				continue
			}
			if strings.Contains(line, "test timed out") || strings.Contains(line, "deadline exceeded") {
				a.run.Timeout = true
			}
			a.output = append(a.output, line)
		case "pass", "fail", "skip":
			a.run.Outcome, a.run.ElapsedMS = e.Action, int64(e.Elapsed*1000)
			if top, _, sub := strings.Cut(e.Test, "/"); sub {
				if p, ok := tests[e.Package+" "+top]; ok {
					p.run.Subtests++
				}
			}
			if !strings.Contains(e.Test, "/") && len(d.Story) < maxLines {
				d.Story = append(d.Story, LogLine{At: e.Time, Action: strings.ToUpper(e.Action), Test: e.Test})
			}
		case "run":
			if !strings.Contains(e.Test, "/") && len(d.Story) < maxLines {
				d.Story = append(d.Story, LogLine{At: e.Time, Action: "RUN", Test: e.Test})
			}
		}
	}
	for _, key := range order {
		a := tests[key]
		top, _, sub := strings.Cut(a.run.Name, "/")
		if p, ok := tests[a.run.Package+" "+top]; ok && sub && a.run.Outcome == "fail" {
			p.run.Timeout = p.run.Timeout || a.run.Timeout
			p.output = append(p.output, a.output...)
		}
	}
	for _, key := range order {
		a := tests[key]
		if a.run.Outcome == "fail" {
			a.run.Excerpt = a.output[max(0, len(a.output)-maxExcerpt):]
			if a.run.Excerpt == nil {
				a.run.Excerpt = []string{}
			}
			d.Failures = append(d.Failures, a.run)
		}
		d.Tests = append(d.Tests, a.run)
	}
}
