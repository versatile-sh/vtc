package playwright_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

const sep = " › "

type fakeRunner struct {
	list    string
	version string
	help    string
	calls   *[][]string
}

func (f fakeRunner) Run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	if dir != "/repo" || name != "npx" {
		return nil, errors.New("unexpected command")
	}
	if f.calls != nil {
		*f.calls = append(*f.calls, args)
	}
	switch {
	case slices.Contains(args, "--version"):
		return []byte(f.version), nil
	case slices.Contains(args, "--help"):
		return []byte(f.help), nil
	case slices.Contains(args, "--list") && slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--reporter=json") }):
		return []byte(f.list), nil
	}
	return nil, errors.New("unexpected args")
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newTests(t *testing.T, list, version string) *playwright.Tests {
	t.Helper()
	pw, err := playwright.New(fakeRunner{list: list, version: version, help: fixture(t, "help-with.txt")})
	if err != nil {
		t.Fatal(err)
	}
	return pw.WithSources(func(file string) ([]byte, error) {
		return os.ReadFile(filepath.Join("testdata", "serial", "tests", file))
	})
}

func serialListing(t *testing.T) playwright.Listing {
	t.Helper()
	l, err := newTests(t, fixture(t, "list-serial.json"), "Version 1.56.1\n").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func parallelListing(t *testing.T) playwright.Listing {
	t.Helper()
	raw := strings.Replace(fixture(t, "list-serial.json"), `"fullyParallel": false`, `"fullyParallel": true`, 1)
	l, err := newTests(t, raw, "Version 1.56.1\n").List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func ids(tests []playwright.Test) []string {
	out := make([]string, len(tests))
	for i, t := range tests {
		out[i] = t.ID
	}
	return out
}

func find(t *testing.T, l playwright.Listing, project, file, title string) playwright.Test {
	t.Helper()
	for _, test := range l.Tests {
		if test.Project == project && test.File == file && test.Title == title {
			return test
		}
	}
	t.Fatalf("no test %s %s %s", project, file, title)
	return playwright.Test{}
}

func shardOf(p playwright.Plan, id string) int {
	for _, s := range p.Shards {
		if slices.Contains(s.IDs, id) {
			return s.Index
		}
	}
	return -1
}

func timesAll(l playwright.Listing, d time.Duration) playwright.Times {
	out := playwright.Times{}
	for _, t := range l.Tests {
		out[t.ID] = d
	}
	return out
}

type attempt struct {
	status string
	retry  int
	ms     float64
	msg    string
}

type entry struct {
	test     playwright.Test
	attempts []attempt
	expected string
}

type specJSON struct {
	Title  string     `json:"title"`
	File   string     `json:"file"`
	Line   int        `json:"line"`
	Column int        `json:"column"`
	Tests  []testJSON `json:"tests"`
}

type testJSON struct {
	ProjectName    string       `json:"projectName"`
	ExpectedStatus string       `json:"expectedStatus"`
	Results        []resultJSON `json:"results"`
}

type resultJSON struct {
	Duration float64    `json:"duration"`
	Retry    int        `json:"retry"`
	Status   string     `json:"status"`
	Errors   []errorMsg `json:"errors,omitempty"`
}

type errorMsg struct {
	Message string `json:"message"`
}

type nodeJSON struct {
	Title  string      `json:"title"`
	File   string      `json:"file,omitempty"`
	Specs  []specJSON  `json:"specs"`
	Suites []*nodeJSON `json:"suites,omitempty"`
}

func reportJSON(t *testing.T, entries ...entry) []byte {
	t.Helper()
	files := map[string]*nodeJSON{}
	var order []string
	for _, e := range entries {
		root := files[e.test.File]
		if root == nil {
			root = &nodeJSON{Title: e.test.File, File: e.test.File}
			files[e.test.File] = root
			order = append(order, e.test.File)
		}
		parts := strings.Split(e.test.Title, sep)
		cur := root
		for _, part := range parts[:len(parts)-1] {
			var next *nodeJSON
			for _, s := range cur.Suites {
				if s.Title == part {
					next = s
				}
			}
			if next == nil {
				next = &nodeJSON{Title: part}
				cur.Suites = append(cur.Suites, next)
			}
			cur = next
		}
		expected := e.expected
		if expected == "" {
			expected = "passed"
		}
		var results []resultJSON
		for _, a := range e.attempts {
			r := resultJSON{Duration: a.ms, Retry: a.retry, Status: a.status}
			if a.msg != "" {
				r.Errors = []errorMsg{{a.msg}}
			}
			results = append(results, r)
		}
		cur.Specs = append(cur.Specs, specJSON{Title: parts[len(parts)-1], File: e.test.File, Line: e.test.Line,
			Tests: []testJSON{{ProjectName: e.test.Project, ExpectedStatus: expected, Results: results}}})
	}
	doc := struct {
		Suites []*nodeJSON `json:"suites"`
		Errors []errorMsg  `json:"errors"`
	}{Errors: []errorMsg{}}
	for _, f := range order {
		doc.Suites = append(doc.Suites, files[f])
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func passed(test playwright.Test, ms float64) entry {
	return entry{test: test, attempts: []attempt{{status: "passed", ms: ms}}}
}

func reportsOf(t *testing.T, p playwright.Plan, byID map[string]entry) [][]byte {
	t.Helper()
	known := map[string]playwright.Test{}
	for _, test := range p.Tests {
		known[test.ID] = test
	}
	var out [][]byte
	for _, s := range p.Shards {
		var entries []entry
		for _, id := range s.IDs {
			e, ok := byID[id]
			if !ok {
				e = passed(known[id], 10)
			}
			entries = append(entries, e)
		}
		out = append(out, reportJSON(t, entries...))
	}
	return out
}
