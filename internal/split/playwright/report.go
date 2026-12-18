package playwright

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

type jsonReport struct {
	Config struct {
		RootDir        string          `json:"rootDir"`
		ConfigFile     string          `json:"configFile"`
		Version        string          `json:"version"`
		Workers        int             `json:"workers"`
		FullyParallel  bool            `json:"fullyParallel"`
		MaxFailures    int             `json:"maxFailures"`
		GlobalSetup    json.RawMessage `json:"globalSetup"`
		GlobalTeardown json.RawMessage `json:"globalTeardown"`
		WebServer      json.RawMessage `json:"webServer"`
		Projects       []jsonProject   `json:"projects"`
		Filtered       []jsonProject   `json:"filteredProjects"`
	} `json:"config"`
	Suites []jsonSuite `json:"suites"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type jsonSuite struct {
	Title  string      `json:"title"`
	Line   int         `json:"line"`
	Column int         `json:"column"`
	Specs  []jsonSpec  `json:"specs"`
	Suites []jsonSuite `json:"suites"`
}

type jsonSpec struct {
	Title  string     `json:"title"`
	File   string     `json:"file"`
	Line   int        `json:"line"`
	Column int        `json:"column"`
	Tests  []jsonTest `json:"tests"`
}

type jsonTest struct {
	ProjectName    string       `json:"projectName"`
	ExpectedStatus string       `json:"expectedStatus"`
	Results        []jsonResult `json:"results"`
}

type jsonResult struct {
	Duration float64 `json:"duration"`
	Retry    int     `json:"retry"`
	Status   string  `json:"status"`
	Errors   []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type suiteRef struct {
	title        string
	line, column int
}

type parsed struct {
	test      Test
	expected  string
	results   []jsonResult
	describes []suiteRef
}

func decodeReport(raw []byte) (jsonReport, error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '{' || (i > 0 && raw[i-1] != '\n') {
			continue
		}
		var rep jsonReport
		dec := json.NewDecoder(bytes.NewReader(raw[i:]))
		if err := dec.Decode(&rep); err == nil {
			return rep, nil
		}
	}
	return jsonReport{}, fmt.Errorf("%w: playwright json report", ErrInvalidInput)
}

var oneLine = strings.NewReplacer("\r", `\r`, "\n", `\n`)

func broken(d suiteRef) bool { return strings.ContainsAny(d.title, "\r\n") }

func parse(raw []byte) ([]parsed, jsonReport, error) {
	rep, err := decodeReport(raw)
	if err != nil {
		return nil, rep, err
	}
	var out []parsed
	seen := map[string]bool{}
	err = walk(rep.Suites, nil, func(spec jsonSpec, test jsonTest, describes []suiteRef) error {
		titles := make([]string, 0, len(describes)+1)
		for _, d := range describes {
			if d.title != "" {
				titles = append(titles, oneLine.Replace(d.title))
			}
		}
		own := oneLine.Replace(spec.Title)
		title := strings.Join(append(titles, own), Sep)
		id, err := ID(test.ProjectName, spec.File, spec.Line, title)
		if err != nil {
			return err
		}
		if seen[id] {
			return fmt.Errorf("%w: duplicate test %s", ErrInvalidInput, id)
		}
		seen[id] = true
		expected := test.ExpectedStatus
		if expected == "" {
			expected = "passed"
		}
		parts := append(titles, own, spec.File)
		hard := own != spec.Title || slices.ContainsFunc(describes, broken) || slices.ContainsFunc(parts, func(p string) bool { return p == "" || strings.Contains(p, "›") })
		padded := slices.ContainsFunc(parts, func(p string) bool { return p != strings.TrimSpace(p) })
		out = append(out, parsed{
			test:      Test{ID: id, Project: test.ProjectName, File: spec.File, Line: spec.Line, Title: title, unlistable: hard || padded, padded: !hard},
			expected:  expected,
			results:   test.Results,
			describes: describes,
		})
		return nil
	})
	if err != nil {
		return nil, rep, err
	}
	return out, rep, nil
}

func walk(suites []jsonSuite, describes []suiteRef, visit func(jsonSpec, jsonTest, []suiteRef) error) error {
	for _, suite := range suites {
		for _, spec := range suite.Specs {
			if len(spec.Tests) == 0 {
				return fmt.Errorf("%w: spec %s:%d has no test", ErrInvalidInput, spec.File, spec.Line)
			}
			for _, test := range spec.Tests {
				if err := visit(spec, test, describes); err != nil {
					return err
				}
			}
		}
		for _, child := range suite.Suites {
			next := append(append([]suiteRef{}, describes...), suiteRef{child.Title, child.Line, child.Column})
			if err := walk([]jsonSuite{child}, next, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

// Outcome is how one test ended across its attempts.
type Outcome string

// The outcomes of a test. Flaky failed an attempt and then passed; DidNotRun was selected and never executed.
const (
	OutcomePassed    Outcome = "passed"
	OutcomeFailed    Outcome = "failed"
	OutcomeFlaky     Outcome = "flaky"
	OutcomeSkipped   Outcome = "skipped"
	OutcomeDidNotRun Outcome = "did-not-run"
)

// Result is one executed test: its outcome, the final attempt's duration, its attempts and the failure messages.
type Result struct {
	ID       string
	Outcome  Outcome
	Duration time.Duration
	Attempts int
	Retries  int
	Messages []string
}

// Passed reports whether the test counts as green: passed, flaky or skipped as declared.
func (r Result) Passed() bool {
	return r.Outcome == OutcomePassed || r.Outcome == OutcomeFlaky || r.Outcome == OutcomeSkipped
}

// Report is one shard's JSON reporter document: its results and the errors Playwright reported outside any test.
type Report struct {
	Results []Result
	Errors  []string
}

// ReadReport reads a JSON reporter document. A test with no result is left out, because it did not run.
func ReadReport(raw []byte) (Report, error) {
	items, rep, err := parse(raw)
	if err != nil {
		return Report{}, err
	}
	var out Report
	for _, e := range rep.Errors {
		out.Errors = append(out.Errors, e.Message)
	}
	for _, item := range items {
		if len(item.results) == 0 {
			continue
		}
		r, err := resultOf(item)
		if err != nil {
			return Report{}, err
		}
		out.Results = append(out.Results, r)
	}
	return out, nil
}

// Unproven says why no pass of a run that exited with exit may be kept: an error outside the tests, a failed test, which may hide a second
// cause of the exit code, or an exit code other than 0; "" when the whole run passed.
func Unproven(raw []byte, exit int) (string, error) {
	rep, err := ReadReport(raw)
	if err != nil {
		return "", err
	}
	if len(rep.Errors) > 0 {
		return "an error outside the tests: " + firstLine(rep.Errors[0]), nil
	}
	if i := slices.IndexFunc(rep.Results, func(r Result) bool { return !r.Passed() }); i >= 0 {
		return "a test of the run failed: " + rep.Results[i].ID, nil
	}
	if exit != 0 {
		return fmt.Sprintf("Playwright exited %d", exit), nil
	}
	return "", nil
}

func resultOf(item parsed) (Result, error) {
	best := item.results[0]
	var expected, unexpected, notRun int
	var messages []string
	for _, res := range item.results {
		if res.Retry >= best.Retry {
			best = res
		}
		switch {
		case res.Status == "interrupted":
			notRun++
		case res.Status == "skipped" && item.expected == "skipped":
		case res.Status == "skipped":
			notRun++
		case res.Status == item.expected:
			expected++
		default:
			unexpected++
		}
		for _, e := range res.Errors {
			messages = append(messages, strings.TrimSpace(e.Message))
		}
	}
	if best.Duration < 0 || best.Retry < 0 {
		return Result{}, fmt.Errorf("%w: negative duration or retry", ErrInvalidInput)
	}
	out := Result{
		ID:       item.test.ID,
		Duration: time.Duration(math.Round(best.Duration * float64(time.Millisecond))),
		Attempts: len(item.results),
		Retries:  best.Retry,
		Messages: messages,
	}
	switch {
	case expected == 0 && unexpected == 0 && notRun > 0:
		out.Outcome = OutcomeDidNotRun
	case expected == 0 && unexpected == 0:
		out.Outcome = OutcomeSkipped
	case unexpected == 0:
		out.Outcome = OutcomePassed
	case expected == 0:
		out.Outcome = OutcomeFailed
	default:
		out.Outcome = OutcomeFlaky
	}
	return out, nil
}
