package ui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

var t0 = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func record(id, branch, commit string, at time.Duration, status string, tests ...runrec.Unit) runrec.Record {
	start := t0.Add(at)
	r := runrec.Record{Schema: runrec.Schema, ID: id, Kind: runrec.KindRun, Gate: "check", Git: runrec.Git{Commit: commit, Branch: branch},
		Start: start, End: start.Add(10 * time.Second), WallMS: 10_000, Status: status,
		Steps:    []runrec.Step{{ID: "test#01", SplitOf: "test", Status: status, WallMS: 9_000, EstimateMS: 8_000}, {ID: "test#02", SplitOf: "test", Status: "passed", WallMS: 4_000, EstimateMS: 5_000}},
		Packages: []runrec.Unit{{Name: "example.com/m/a", Step: "test#01", Outcome: "pass", MS: 8_000}, {Name: "example.com/m/b", Step: "test#02", Outcome: "pass", MS: 3_000}},
		Tests:    tests, Flaky: []runrec.Flaky{}, Hints: []runrec.Hint{{Kind: "dominant-test", Subject: "example.com/m/a.TestBig", ImpactMS: 7_000, Detail: "example.com/m/a.TestBig takes 90% of example.com/m/a"}}}
	return r
}

func unit(name, outcome string, ms int64) runrec.Unit {
	return runrec.Unit{Name: name, Package: "example.com/m/a", Step: "test#01", Outcome: outcome, MS: ms}
}

func write(t *testing.T, root string, recs ...runrec.Record) {
	t.Helper()
	for _, r := range recs {
		if _, err := runrec.Write(root, r, 0); err != nil {
			t.Fatal(err)
		}
	}
}

func fixture(t *testing.T) (root, state string) {
	t.Helper()
	dir := t.TempDir()
	root, state = filepath.Join(dir, "runs"), filepath.Join(dir, "ui")
	write(t, root,
		record("20261215T120000Z-aaaaaaa-parallel", "main", "aaaaaaa", 0, "passed", unit("example.com/m/a.TestBig", "pass", 7_000)),
		record("20261215T130000Z-bbbbbbb-parallel", "main", "bbbbbbb", time.Hour, "failed", unit("example.com/m/a.TestBig", "pass", 7_200), unit("example.com/m/a.TestEdge", "fail", 300)),
	)
	return root, state
}

func TestLoadNumbersRunsOnceAndKeepsTheNumbersAsRecordsArrive(t *testing.T) {
	root, state := fixture(t)
	c, err := Load(root, state)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Runs) != 2 || c.Runs[0].N != 1 || c.Runs[1].N != 2 {
		t.Fatalf("runs %+v", c.Runs)
	}
	write(t, root, record("20261215T140000Z-ccccccc-parallel", "feat/x", "ccccccc", 2*time.Hour, "passed"))
	c, err = Load(root, state)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Get("#3"); !ok || got.Branch != "feat/x" {
		t.Fatalf("run #3: %+v %v", got, ok)
	}
	if got, ok := c.Get("20261215T120000Z-aaaaaaa-parallel"); !ok || got.N != 1 {
		t.Fatalf("run by id: %+v", got)
	}
	sh := c.Runs[1].Shards[0]
	if sh.Step != "test#01" || len(sh.Failed) != 1 || sh.TopUnit != "example.com/m/a.TestBig" || !sh.Whole || c.Runs[1].PlanMS != 8_000 {
		t.Fatalf("shard %+v plan %d", sh, c.Runs[1].PlanMS)
	}
}

func TestLoadGroupsTheCIShardRecordsOfOneRun(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	for i := range 2 {
		r := record("20261215T12000"+string(rune('0'+i))+"Z-aaaaaaa-shard"+string(rune('0'+i))+"-test", "main", "aaaaaaa", time.Duration(i)*time.Second, "passed",
			runrec.Unit{Name: "p.TestX" + string(rune('A'+i)), Step: "test", Outcome: "pass", MS: 100})
		r.Kind, r.Task, r.Shard = runrec.KindShard, "test", &runrec.ShardOf{Index: i, Of: 2}
		r.Steps = []runrec.Step{{ID: "test", Status: "passed", WallMS: 5_000, EstimateMS: 4_000}}
		write(t, root, r)
	}
	c, err := Load(root, filepath.Join(t.TempDir(), "ui"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Runs) != 1 {
		t.Fatalf("want one run, got %d", len(c.Runs))
	}
	r := c.Runs[0]
	if len(r.Shards) != 2 || r.Shards[1].Index != 1 || r.Shards[1].Tests != 1 || !r.Full || r.WallMS != 11_000 {
		t.Fatalf("grouped run %+v", r)
	}
}

func TestACIRunWithAShardThatLeftNoRecordFails(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	for _, i := range []int{0, 2} {
		r := record("20261215T12000"+string(rune('0'+i))+"Z-aaaaaaa-shard"+string(rune('0'+i))+"-test", "main", "aaaaaaa", time.Duration(i)*time.Second, "passed",
			runrec.Unit{Name: "p.TestX" + string(rune('A'+i)), Step: "test", Outcome: "pass", MS: 100})
		r.Kind, r.Task, r.Shard = runrec.KindShard, "test", &runrec.ShardOf{Index: i, Of: 3}
		r.Steps = []runrec.Step{{ID: "test", Status: "passed", WallMS: 5_000, EstimateMS: 4_000}}
		write(t, root, r)
	}
	c, err := Load(root, filepath.Join(t.TempDir(), "ui"))
	if err != nil {
		t.Fatal(err)
	}
	r := c.Runs[0]
	if r.Status != "failed" || r.Full || len(r.Missing) != 1 || r.Missing[0] != 1 {
		t.Fatalf("run with a lost shard: status %q full %v missing %v", r.Status, r.Full, r.Missing)
	}
	if got := rnTitle(r, nil); got != "Shard 1 of 3 left no record" {
		t.Fatalf("title %q", got)
	}
}

func TestFindingsKeepTheirNumberAndCloseWhenTheLatestRunNoLongerShowsThem(t *testing.T) {
	root, state := fixture(t)
	c, _ := Load(root, state)
	now := t0.Add(3 * time.Hour)
	all, err := Findings(c, Project{DefaultBranch: "main"}, state, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]Finding{}
	for _, f := range all {
		byKind[f.Kind] = f
	}
	failure, dominant := byKind[KindTestFailure], byKind["dominant-test"]
	if failure.State != StateOpen || failure.Last != 2 || dominant.State != StateOpen || len(dominant.Runs) != 2 || dominant.Title != "Split TestBig" {
		t.Fatalf("findings %+v", all)
	}
	write(t, root, record("20261215T150000Z-ddddddd-parallel", "main", "ddddddd", 3*time.Hour, "passed"))
	c, _ = Load(root, state)
	again, err := Findings(c, Project{DefaultBranch: "main"}, state, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range again {
		if f.Kind == KindTestFailure && (f.N != failure.N || f.State != StateFixed) {
			t.Fatalf("failure after a clean run: %+v", f)
		}
	}
	if err := SetIgnored(state, dominant.Key, true); err != nil {
		t.Fatal(err)
	}
	again, _ = Findings(c, Project{DefaultBranch: "main"}, state, now, nil)
	if again[len(again)-1].State != StateIgnored || again[len(again)-1].N != dominant.N {
		t.Fatalf("ignored finding not last: %+v", again)
	}
}

func TestAFailedTestThatVtcFlakyNamesIsAFlakyFinding(t *testing.T) {
	root, state := fixture(t)
	c, _ := Load(root, state)
	all, err := Findings(c, Project{DefaultBranch: "main"}, state, t0.Add(3*time.Hour), []FlakyTest{{Name: "example.com/m/a.TestEdge", Failed: 1, Runs: 2, Source: "runs"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if f.Kind == KindTestFailure {
			t.Fatalf("a flaky test was reported as a failure: %+v", f)
		}
	}
	for _, f := range all {
		if f.Kind == "flaky" {
			p := PromptFor(f, c, Project{Name: "m", Module: "example.com/m", DefaultBranch: "main"})
			if !strings.Contains(p.Markdown, "go test -race -shuffle=on -count=100 -run '^TestEdge$' ./a") || !strings.Contains(p.Markdown, "## Report back") || p.SHA256 == "" {
				t.Fatalf("flaky prompt:\n%s", p.Markdown)
			}
			return
		}
	}
	t.Fatal("no flaky finding")
}

func TestPromptsAnchorSubtestsAndNameTheModuleDirectory(t *testing.T) {
	if got := anchored("TestA/case_1"); got != "^TestA$/^case_1$" {
		t.Fatal(got)
	}
	for pkg, want := range map[string]string{"example.com/m": ".", "example.com/m/x/y": "./x/y", "other.org/z": "other.org/z", "": "./..."} {
		if got := packageDir(pkg, "example.com/m"); got != want {
			t.Errorf("packageDir(%q) = %q, want %q", pkg, got, want)
		}
	}
	if pkg, test := splitTest("example.com/m/a.TestBig/sub.case"); pkg != "example.com/m/a" || test != "TestBig/sub.case" {
		t.Fatal(pkg, test)
	}
}

func TestStepReadsFailuresSubtestsAndTimeoutsFromTheResultsStream(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "20261215T120000Z-aaaaaaa-parallel")
	if err := os.MkdirAll(filepath.Join(dir, "steps"), 0o750); err != nil {
		t.Fatal(err)
	}
	report := `{"schema":1,"steps":[{"id":"test#01","results":"steps/test#01.json","log":"steps/test#01.log"},{"id":"evil","results":"../../etc/passwd"}]}`
	stream := strings.Join([]string{
		`{"Time":"2026-12-15T12:00:00Z","Action":"run","Package":"p","Test":"TestA"}`,
		`{"Time":"2026-12-15T12:00:00Z","Action":"run","Package":"p","Test":"TestA/one"}`,
		`{"Time":"2026-12-15T12:00:01Z","Action":"output","Package":"p","Test":"TestA/one","Output":"    a_test.go:9: context deadline exceeded after 1s\n"}`,
		`{"Time":"2026-12-15T12:00:01Z","Action":"fail","Package":"p","Test":"TestA/one","Elapsed":1}`,
		`{"Time":"2026-12-15T12:00:01Z","Action":"fail","Package":"p","Test":"TestA","Elapsed":1.2}`,
		`{"Time":"2026-12-15T12:00:01Z","Action":"pass","Package":"p","Test":"TestB","Elapsed":0.1}`,
	}, "\n")
	for name, text := range map[string]string{"report.json": report, "steps/test#01.json": stream, "steps/test#01.log": "log text"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Step(root, "20261215T120000Z-aaaaaaa-parallel", "test#01")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Failures) != 2 || !d.Failures[0].Timeout || d.Failures[0].Subtests != 1 || d.Failures[0].ElapsedMS != 1200 || d.Log != "log text" || len(d.Story) != 3 {
		t.Fatalf("detail %+v", d)
	}
	if d, err := Step(root, "20261215T120000Z-aaaaaaa-parallel", "evil"); err != nil || len(d.Tests) != 0 {
		t.Fatalf("a results path outside the run was read: %+v %v", d, err)
	}
	if _, err := Step(root, "../x", "test#01"); err == nil {
		t.Fatal("a run name that is a path was read")
	}
}

func TestTheServerAnswersLoopbackHostsOnlyAndWritesOnlyWithItsHeader(t *testing.T) {
	root, state := fixture(t)
	app := New(Source{Root: root, State: state, Project: Project{DefaultBranch: "main"}, Now: func() time.Time { return t0.Add(3 * time.Hour) }})
	h := app.Handler()
	do := func(method, host, path, body string, header map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Host = host
		for k, v := range header {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := do("GET", "evil.example:7357", "/api/shell", "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("foreign host: %d", w.Code)
	}
	w := do("GET", "127.0.0.1:7357", "/api/shell", "", nil)
	var shell shellDoc
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &shell) != nil || shell.Runs != 2 || shell.Open == 0 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("shell %d %s", w.Code, w.Body)
	}
	if w := do("GET", "localhost:7357", "/", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "app.js") {
		t.Fatalf("index %d", w.Code)
	}
	if w := do("POST", "localhost", "/api/insights/1/ignore", `{"ignored":true}`, map[string]string{"Content-Type": "application/json"}); w.Code != http.StatusForbidden {
		t.Fatalf("post without the header: %d", w.Code)
	}
	if w := do("POST", "[::1]:7357", "/api/insights/1/handoff", `{"branch":"fix/1-x"}`, map[string]string{"Content-Type": "application/json", "X-VTC-UI": "1"}); w.Code != 200 {
		t.Fatalf("handoff %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{"a..b", "", "-x", "--upload-pack=x", "fix/", "fix.lock", "@"} {
		if w := do("POST", "localhost", "/api/insights/1/handoff", `{"branch":"`+bad+`"}`, map[string]string{"Content-Type": "application/json", "X-VTC-UI": "1"}); w.Code != http.StatusBadRequest {
			t.Fatalf("bad branch %q %d", bad, w.Code)
		}
	}
	hs, err := Handoffs(state)
	if err != nil || len(hs) != 1 || hs[0].Branch != "fix/1-x" || hs[0].PromptSHA == "" {
		t.Fatalf("handoffs %+v %v", hs, err)
	}
	if w := do("GET", "localhost", "/api/insights/1/prompt.md", "", nil); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "## Goal") {
		t.Fatalf("prompt.md %d %s", w.Code, w.Body)
	}
	if w := do("GET", "localhost", "/api/runs/999/steps/x", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown run %d", w.Code)
	}
}
