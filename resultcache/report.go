package resultcache

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

var errReport = errors.New("result cache: malformed report")

// Fragments splits a JSON report into one fragment per test file, keyed by slash path: Jest paths are made relative
// to root (and so is each fragment's name); Playwright paths stay as the report writes them, relative to its rootDir.
func Fragments(tool Tool, report []byte, root string) (map[string]json.RawMessage, error) {
	top, err := object(report)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	switch tool {
	case Jest:
		files, err := list(top, "testResults")
		if err != nil {
			return nil, err
		}
		for _, raw := range files {
			f, err := object(raw)
			if err != nil {
				return nil, err
			}
			var name string
			if err := json.Unmarshal(f["name"], &name); err != nil {
				return nil, fmt.Errorf("%w: a test result has no name", errReport)
			}
			rel, err := relative(root, name)
			if err != nil {
				return nil, err
			}
			if f["name"], err = marshal(rel); err != nil {
				return nil, err
			}
			if _, dup := out[rel]; dup {
				return nil, fmt.Errorf("%w: %s appears twice", errReport, rel)
			}
			if out[rel], err = marshal(f); err != nil {
				return nil, err
			}
		}
	case Playwright:
		suites, err := list(top, "suites")
		if err != nil {
			return nil, err
		}
		for _, raw := range suites {
			var s struct {
				File string `json:"file"`
			}
			if err := json.Unmarshal(raw, &s); err != nil || s.File == "" {
				return nil, fmt.Errorf("%w: a suite has no file", errReport)
			}
			if _, dup := out[s.File]; dup {
				return nil, fmt.Errorf("%w: %s appears twice", errReport, s.File)
			}
			out[s.File] = raw
		}
	default:
		return nil, fmt.Errorf("%w: unknown tool %q", ErrUncacheable, tool)
	}
	return out, nil
}

// Merge splices replayed entries into the JSON report of the files that ran (nil when none ran), in file order, adds
// their counts to the totals and reports whether the merged run passed; a file both ran and replayed is an error.
func Merge(tool Tool, base []byte, root string, entries []Entry) ([]byte, bool, error) {
	for _, e := range entries {
		if e.Tool != tool {
			return nil, false, fmt.Errorf("result cache: a %s entry in a %s report", e.Tool, tool)
		}
		if err := validate(e); err != nil {
			return nil, false, err
		}
	}
	switch tool {
	case Jest:
		return mergeJest(base, root, entries)
	case Playwright:
		return mergePlaywright(base, entries)
	}
	return nil, false, fmt.Errorf("%w: unknown tool %q", ErrUncacheable, tool)
}

const jestSkeleton = `{"numFailedTestSuites":0,"numFailedTests":0,"numPassedTestSuites":0,"numPassedTests":0,` +
	`"numPendingTestSuites":0,"numPendingTests":0,"numRuntimeErrorTestSuites":0,"numTodoTests":0,"numTotalTestSuites":0,` +
	`"numTotalTests":0,"openHandles":[],"startTime":0,"success":true,"testResults":[],"wasInterrupted":false}`

const playwrightSkeleton = `{"config":{},"suites":[],"errors":[],` +
	`"stats":{"duration":0,"expected":0,"skipped":0,"unexpected":0,"flaky":0}}`

type jestFile struct {
	Name             string          `json:"name"`
	Status           string          `json:"status"`
	Message          string          `json:"message"`
	FailureMessage   *string         `json:"failureMessage"`
	TestExecError    json.RawMessage `json:"testExecError"`
	AssertionResults []struct {
		Status string `json:"status"`
	} `json:"assertionResults"`
}

type jestCounts struct {
	passed, pending, todo int64
}

func jestPassed(file string, fragment json.RawMessage) error {
	_, err := jestCount(file, fragment)
	return err
}

func jestCount(file string, fragment json.RawMessage) (jestCounts, error) {
	var f jestFile
	if err := json.Unmarshal(fragment, &f); err != nil {
		return jestCounts{}, fmt.Errorf("%w: %s: %w", ErrUncacheable, file, err)
	}
	switch {
	case f.Name != file:
		return jestCounts{}, fmt.Errorf("%w: the fragment of %s names %q", ErrUncacheable, file, f.Name)
	case f.Status != "passed" || f.Message != "" || (f.FailureMessage != nil && *f.FailureMessage != ""):
		return jestCounts{}, fmt.Errorf("%w: %s did not pass", ErrUncacheable, file)
	case len(f.TestExecError) > 0 && string(f.TestExecError) != "null":
		return jestCounts{}, fmt.Errorf("%w: %s failed to run", ErrUncacheable, file)
	case len(f.AssertionResults) == 0:
		return jestCounts{}, fmt.Errorf("%w: %s has no tests", ErrUncacheable, file)
	}
	var c jestCounts
	for _, a := range f.AssertionResults {
		switch a.Status {
		case "passed":
			c.passed++
		case "pending", "skipped", "disabled":
			c.pending++
		case "todo":
			c.todo++
		default:
			return jestCounts{}, fmt.Errorf("%w: a test of %s is %s", ErrUncacheable, file, a.Status)
		}
	}
	if c.passed == 0 {
		return jestCounts{}, fmt.Errorf("%w: %s has no passing test", ErrUncacheable, file)
	}
	return c, nil
}

func mergeJest(base []byte, root string, entries []Entry) ([]byte, bool, error) {
	if len(bytes.TrimSpace(base)) == 0 {
		base = []byte(jestSkeleton)
	}
	top, err := object(base)
	if err != nil {
		return nil, false, err
	}
	files, err := list(top, "testResults")
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for _, raw := range files {
		var f struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, false, fmt.Errorf("%w: %w", errReport, err)
		}
		seen[f.Name] = true
	}
	for _, e := range entries {
		abs := filepath.Join(root, filepath.FromSlash(e.File))
		if seen[abs] {
			return nil, false, fmt.Errorf("result cache: %s both ran and was replayed", e.File)
		}
		seen[abs] = true
		c, err := jestCount(e.File, e.Fragment)
		if err != nil {
			return nil, false, err
		}
		f, err := object(e.Fragment)
		if err != nil {
			return nil, false, err
		}
		if f["name"], err = marshal(abs); err != nil {
			return nil, false, err
		}
		raw, err := marshal(f)
		if err != nil {
			return nil, false, err
		}
		files = append(files, raw)
		for key, n := range map[string]int64{
			"numTotalTestSuites": 1, "numPassedTestSuites": 1, "numPassedTests": c.passed, "numPendingTests": c.pending,
			"numTodoTests": c.todo, "numTotalTests": c.passed + c.pending + c.todo,
		} {
			if err := add(top, key, n); err != nil {
				return nil, false, err
			}
		}
	}
	if err := sortBy(files, "name"); err != nil {
		return nil, false, err
	}
	if top["testResults"], err = marshal(files); err != nil {
		return nil, false, err
	}
	var ok bool
	if err := json.Unmarshal(top["success"], &ok); err != nil {
		return nil, false, fmt.Errorf("%w: success: %w", errReport, err)
	}
	out, err := marshal(top)
	return out, ok, err
}

type playwrightSuite struct {
	File   string            `json:"file"`
	Specs  []playwrightSpec  `json:"specs"`
	Suites []playwrightSuite `json:"suites"`
}

type playwrightSpec struct {
	Tests []struct {
		Status         string `json:"status"`
		ExpectedStatus string `json:"expectedStatus"`
		Results        []struct {
			Retry  int    `json:"retry"`
			Status string `json:"status"`
		} `json:"results"`
	} `json:"tests"`
}

type playwrightCounts struct {
	expected, skipped int64
}

func playwrightPassed(file string, fragment json.RawMessage) error {
	_, err := playwrightCount(file, fragment)
	return err
}

func playwrightCount(file string, fragment json.RawMessage) (playwrightCounts, error) {
	var s playwrightSuite
	if err := json.Unmarshal(fragment, &s); err != nil {
		return playwrightCounts{}, fmt.Errorf("%w: %s: %w", ErrUncacheable, file, err)
	}
	if s.File != file {
		return playwrightCounts{}, fmt.Errorf("%w: the fragment of %s names %q", ErrUncacheable, file, s.File)
	}
	var c playwrightCounts
	var walk func(playwrightSuite) error
	walk = func(s playwrightSuite) error {
		for _, sp := range s.Specs {
			for _, t := range sp.Tests {
				if len(t.Results) > 1 {
					return fmt.Errorf("%w: a test of %s ran more than once", ErrUncacheable, file)
				}
				for _, r := range t.Results {
					if r.Retry != 0 || (r.Status != "passed" && r.Status != "skipped") {
						return fmt.Errorf("%w: a test of %s ended %s on retry %d", ErrUncacheable, file, r.Status, r.Retry)
					}
				}
				switch t.Status {
				case "expected":
					if len(t.Results) != 1 || t.Results[0].Status != "passed" {
						return fmt.Errorf("%w: a test of %s has no passing result", ErrUncacheable, file)
					}
					c.expected++
				case "skipped":
					if t.ExpectedStatus != "skipped" {
						return fmt.Errorf("%w: a test of %s was cut short, not skipped by its code", ErrUncacheable, file)
					}
					c.skipped++
				default:
					return fmt.Errorf("%w: a test of %s is %s", ErrUncacheable, file, t.Status)
				}
			}
		}
		for _, child := range s.Suites {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(s); err != nil {
		return playwrightCounts{}, err
	}
	if c.expected == 0 {
		return playwrightCounts{}, fmt.Errorf("%w: %s has no passing test", ErrUncacheable, file)
	}
	return c, nil
}

func mergePlaywright(base []byte, entries []Entry) ([]byte, bool, error) {
	if len(bytes.TrimSpace(base)) == 0 {
		base = []byte(playwrightSkeleton)
	}
	top, err := object(base)
	if err != nil {
		return nil, false, err
	}
	suites, err := list(top, "suites")
	if err != nil {
		return nil, false, err
	}
	stats, err := object(top["stats"])
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	for _, raw := range suites {
		var s struct {
			File string `json:"file"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, false, fmt.Errorf("%w: %w", errReport, err)
		}
		seen[s.File] = true
	}
	for _, e := range entries {
		if seen[e.File] {
			return nil, false, fmt.Errorf("result cache: %s both ran and was replayed", e.File)
		}
		seen[e.File] = true
		c, err := playwrightCount(e.File, e.Fragment)
		if err != nil {
			return nil, false, err
		}
		suites = append(suites, e.Fragment)
		if err := add(stats, "expected", c.expected); err != nil {
			return nil, false, err
		}
		if err := add(stats, "skipped", c.skipped); err != nil {
			return nil, false, err
		}
	}
	if err := sortBy(suites, "file"); err != nil {
		return nil, false, err
	}
	if top["suites"], err = marshal(suites); err != nil {
		return nil, false, err
	}
	if top["stats"], err = marshal(stats); err != nil {
		return nil, false, err
	}
	var unexpected int64
	if raw, ok := stats["unexpected"]; ok {
		if err := json.Unmarshal(raw, &unexpected); err != nil {
			return nil, false, fmt.Errorf("%w: stats.unexpected: %w", errReport, err)
		}
	}
	var errs []json.RawMessage
	if raw, ok := top["errors"]; ok {
		if err := json.Unmarshal(raw, &errs); err != nil {
			return nil, false, fmt.Errorf("%w: errors: %w", errReport, err)
		}
	}
	out, err := marshal(top)
	return out, unexpected == 0 && len(errs) == 0, err
}

func object(raw []byte) (map[string]json.RawMessage, error) {
	if i := bytes.IndexByte(raw, '{'); i > 0 {
		raw = raw[i:]
	}
	var m map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&m); err != nil || m == nil {
		return nil, fmt.Errorf("%w: not a JSON object", errReport)
	}
	return m, nil
}

func list(m map[string]json.RawMessage, key string) ([]json.RawMessage, error) {
	var out []json.RawMessage
	if err := json.Unmarshal(m[key], &out); err != nil || out == nil {
		return nil, fmt.Errorf("%w: no %s list", errReport, key)
	}
	return out, nil
}

func add(m map[string]json.RawMessage, key string, n int64) error {
	var v int64
	if raw, ok := m[key]; ok {
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("%w: %s: %w", errReport, key, err)
		}
	}
	m[key] = json.RawMessage(strconv.FormatInt(v+n, 10))
	return nil
}

func sortBy(items []json.RawMessage, field string) error {
	type keyed struct {
		key string
		raw json.RawMessage
	}
	pairs := make([]keyed, len(items))
	for i, raw := range items {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return fmt.Errorf("%w: %w", errReport, err)
		}
		pairs[i].raw = raw
		_ = json.Unmarshal(m[field], &pairs[i].key)
	}
	slices.SortStableFunc(pairs, func(a, b keyed) int { return strings.Compare(a.key, b.key) })
	for i, p := range pairs {
		items[i] = p.raw
	}
	return nil
}

func marshal(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("result cache: encode: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
