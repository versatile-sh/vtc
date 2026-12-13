package flaky

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecheckLabels(t *testing.T) {
	const repeats = 3
	exitFail := commandExit(t, 1)
	var runs scripted
	var half int
	runs.fn = func(args []string) ([]byte, error) {
		switch flagValue(args, "-run") {
		case "^TestAlways$":
			return []byte(resultJSON("a", "TestAlways", "fail")), exitFail
		case "^TestHalf$":
			runs.mu.Lock()
			half++
			n := half
			runs.mu.Unlock()
			if n%2 == 1 {
				return []byte(resultJSON("b", "TestHalf", "fail")), exitFail
			}
			return []byte(resultJSON("b", "TestHalf", "pass")), nil
		case "^TestFollow$":
			return []byte(resultJSON("c", "TestFollow", "pass")), nil
		case "^TestCrash$":
			return []byte(crashJSON("d", "TestCrash")), exitFail
		default:
			return []byte(resultJSON("e", "TestLater", "fail")), exitFail
		}
	}
	clock := &stepClock{allow: 1 + repeats*3 + 1, start: time.Unix(0, 0), budget: defaultBudget}
	var stream bytes.Buffer
	for _, row := range []struct{ pkg, name string }{
		{"a", "TestAlways"},
		{"b", "TestHalf"},
		{"c", "TestFollow"},
		{"d", "TestCrash"},
		{"e", "TestLater"},
	} {
		stream.WriteString(failJSON(row.pkg, row.name))
	}
	report, err := Recheck(t.Context(), []io.Reader{&stream}, Options{
		Root:     "/mod",
		Flags:    []string{"-race", "-tags=integration", "-count", "4", "-run", "TestNope"},
		Repeats:  repeats,
		Parallel: 1,
		Budget:   defaultBudget,
		Now:      clock.Now,
		Runner:   &runs,
	})
	if err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if report.Verdict != VerdictFail {
		t.Fatalf("verdict %q", report.Verdict)
	}
	want := map[string]string{
		"TestAlways": LabelFailing,
		"TestHalf":   LabelFlaky,
		"TestFollow": LabelPassesAlone,
		"TestCrash":  LabelFailing,
		"TestLater":  LabelNotRechecked,
	}
	if len(report.Tests) != len(want) {
		t.Fatalf("tests %#v", report.Tests)
	}
	for _, it := range report.Tests {
		if it.Label != want[it.Name] {
			t.Fatalf("%s label %q\n%s", it.Name, it.Label, report.Text())
		}
		switch it.Name {
		case "TestAlways":
			if it.Runs != repeats || it.Passed != 0 || it.Failed != repeats {
				t.Fatalf("always %#v", it)
			}
		case "TestHalf":
			if it.Passed == 0 || it.Failed == 0 || it.Runs != repeats {
				t.Fatalf("half %#v", it)
			}
		case "TestFollow":
			if it.Passed != repeats || it.Failed != 0 {
				t.Fatalf("follow %#v", it)
			}
		case "TestCrash":
			if it.Runs != 1 || it.Label != LabelFailing || !strings.Contains(it.Reason, "panic: binary killed") {
				t.Fatalf("crash %#v", it)
			}
		case "TestLater":
			if it.Runs != 0 || it.Reason != "time budget" {
				t.Fatalf("later %#v", it)
			}
		}
	}
	text := report.Text()
	for _, label := range []string{LabelFailing, LabelFlaky, LabelPassesAlone, LabelNotRechecked, "verdict: fail"} {
		if !strings.Contains(text, label) {
			t.Fatalf("text missing %q\n%s", label, text)
		}
	}
	raw, err := report.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Verdict != VerdictFail || len(decoded.Tests) != len(want) {
		t.Fatalf("json %#v", decoded)
	}
	for _, call := range runs.calls {
		run := flagValue(call, "-run")
		if strings.Contains(run, "/") {
			t.Fatalf("run pattern uses a subtest name: %s", run)
		}
		if !slicesContains(call, "-race") || !slicesContains(call, "-tags=integration") || !slicesContains(call, "-count=1") {
			t.Fatalf("flags %v", call)
		}
		if slicesContains(call, "4") || slicesContains(call, "TestNope") || slicesContains(call, "-count") {
			t.Fatalf("original -count or -run survived: %v", call)
		}
	}
	if flagValue(runs.calls[0], "-run") != "^TestAlways$" {
		t.Fatalf("first run %v", runs.calls[0])
	}
}

func TestRecheckEscapesRunPattern(t *testing.T) {
	exitFail := commandExit(t, 1)
	var runs scripted
	runs.fn = func(args []string) ([]byte, error) {
		return []byte(resultJSON("p", "TestA.B+", "fail")), exitFail
	}
	report, err := Recheck(t.Context(), []io.Reader{bytes.NewBufferString(failJSON("p", "TestA.B+"))}, Options{
		Repeats: 1, Parallel: 1, Now: fixedNow(), Runner: &runs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs.calls) != 1 || flagValue(runs.calls[0], "-run") != `^TestA\.B\+$` {
		t.Fatalf("args %v", runs.calls)
	}
	if report.Tests[0].Label != LabelFailing || report.Verdict != VerdictFail {
		t.Fatalf("%#v", report)
	}
}

func TestRecheckFoldsSubtests(t *testing.T) {
	var runs scripted
	runs.fn = func(args []string) ([]byte, error) {
		return []byte(resultJSON("p", "TestParent", "pass")), nil
	}
	stream := failJSON("p", "TestParent/Child(1)") + failJSON("p", "TestParent")
	report, err := Recheck(t.Context(), []io.Reader{bytes.NewBufferString(stream)}, Options{
		Repeats: 2, Parallel: 1, Now: fixedNow(), Runner: &runs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Tests) != 1 || report.Tests[0].Name != "TestParent" || report.Tests[0].Label != LabelPassesAlone {
		t.Fatalf("%#v", report.Tests)
	}
	if len(runs.calls) != 2 || flagValue(runs.calls[0], "-run") != "^TestParent$" {
		t.Fatalf("args %v", runs.calls)
	}
}

func TestRecheckBuildFailureIsNotRerun(t *testing.T) {
	var runs scripted
	runs.fn = func(args []string) ([]byte, error) {
		t.Errorf("runner called for a build failure: %v", args)
		return nil, errors.New("called")
	}
	stream := strings.Join([]string{
		`{"Action":"build-output","ImportPath":"p [p.test]","Output":"./bad_test.go:4:14: cannot use \"no\"\n"}`,
		`{"Action":"build-fail","ImportPath":"p [p.test]"}`,
		`{"Action":"output","Package":"p","Output":"FAIL\tp [build failed]\n"}`,
		`{"Action":"fail","Package":"p","FailedBuild":"p [p.test]"}`,
	}, "\n")
	report, err := Recheck(t.Context(), []io.Reader{bytes.NewBufferString(stream)}, Options{
		Repeats: 3, Parallel: 1, Now: fixedNow(), Runner: &runs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs.calls) != 0 || len(report.Tests) != 1 {
		t.Fatalf("calls %d report %#v", len(runs.calls), report)
	}
	if report.Verdict != VerdictFail || report.Tests[0].Label != LabelFailing || report.Tests[0].Runs != 0 {
		t.Fatalf("%#v", report.Tests[0])
	}
	if !strings.Contains(report.Tests[0].Reason, "bad_test.go") {
		t.Fatalf("reason %q", report.Tests[0].Reason)
	}
}

func TestRecheckStopsWhenTheRunnerCannotStart(t *testing.T) {
	var runs scripted
	runs.fn = func(args []string) ([]byte, error) {
		return nil, errors.New("go: not found")
	}
	stream := failJSON("a", "TestA") + failJSON("b", "TestB")
	report, err := Recheck(t.Context(), []io.Reader{bytes.NewBufferString(stream)}, Options{
		Repeats: 3, Parallel: 1, Now: fixedNow(), Runner: &runs,
	})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if report.Verdict != VerdictFail || len(report.Tests) != 2 || len(runs.calls) != 1 {
		t.Fatalf("calls %d %#v", len(runs.calls), report.Tests)
	}
	for _, it := range report.Tests {
		if it.Label != LabelNotRechecked {
			t.Fatalf("%#v", it)
		}
	}
}

func TestRecheckRejectsBrokenInput(t *testing.T) {
	if _, err := Recheck(t.Context(), []io.Reader{nil}, Options{}); err == nil {
		t.Fatal("nil stream")
	}
	_, err := Recheck(t.Context(), []io.Reader{bytes.NewBufferString("{\"Action\":\n")}, Options{})
	if err == nil {
		t.Fatal("broken json")
	}
}

type scripted struct {
	mu    sync.Mutex
	calls [][]string
	fn    func(args []string) ([]byte, error)
}

func (s *scripted) Run(ctx context.Context, dir string, args []string, env []string) ([]byte, error) {
	s.mu.Lock()
	s.calls = append(s.calls, append([]string(nil), args...))
	s.mu.Unlock()
	return s.fn(args)
}

type stepClock struct {
	mu     sync.Mutex
	n      int
	allow  int
	start  time.Time
	budget time.Duration
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if c.n <= c.allow {
		return c.start
	}
	return c.start.Add(c.budget + time.Second)
}

func fixedNow() func() time.Time {
	start := time.Unix(0, 0)
	return func() time.Time { return start }
}

func commandExit(t *testing.T, code int) error {
	t.Helper()
	cmd := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code))
	err := cmd.Run()
	if err == nil {
		t.Fatalf("exit %d returned nil", code)
	}
	return err
}

func failJSON(pkg, name string) string {
	body, _ := json.Marshal(map[string]string{"Action": "fail", "Package": pkg, "Test": name})
	return string(body) + "\n"
}

func resultJSON(pkg, name, action string) string {
	run, _ := json.Marshal(map[string]string{"Action": "run", "Package": pkg, "Test": name})
	end, _ := json.Marshal(map[string]string{"Action": action, "Package": pkg, "Test": name})
	pkgAction := "pass"
	if action == "fail" {
		pkgAction = "fail"
	}
	done, _ := json.Marshal(map[string]string{"Action": pkgAction, "Package": pkg})
	return string(run) + "\n" + string(end) + "\n" + string(done) + "\n"
}

func crashJSON(pkg, name string) string {
	run, _ := json.Marshal(map[string]string{"Action": "run", "Package": pkg, "Test": name})
	out, _ := json.Marshal(map[string]string{"Action": "output", "Package": pkg, "Test": name, "Output": "panic: binary killed\n"})
	end, _ := json.Marshal(map[string]string{"Action": "fail", "Package": pkg})
	return string(run) + "\n" + string(out) + "\n" + string(end) + "\n"
}

func flagValue(args []string, name string) string {
	for i, arg := range args {
		if arg == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func slicesContains(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func TestRecheckCountsARerunWhoseTestMainFailedAsAFailure(t *testing.T) {
	exitFail := commandExit(t, 1)
	runs := scripted{fn: func([]string) ([]byte, error) {
		run, _ := json.Marshal(map[string]string{"Action": "run", "Package": "p", "Test": "TestFailOnce"})
		pass, _ := json.Marshal(map[string]string{"Action": "pass", "Package": "p", "Test": "TestFailOnce"})
		done, _ := json.Marshal(map[string]string{"Action": "fail", "Package": "p"})
		return []byte(string(run) + "\n" + string(pass) + "\n" + string(done) + "\n"), exitFail
	}}
	report, err := Recheck(t.Context(), []io.Reader{strings.NewReader(failJSON("p", "TestFailOnce"))}, Options{
		Root: "/mod", Repeats: 3, Parallel: 1, Budget: defaultBudget, Now: time.Now, Runner: &runs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Tests) != 1 || report.Tests[0].Label != LabelFailing || report.Tests[0].Passed != 0 {
		t.Fatalf("a test that passes while its TestMain exits 1 is labelled %#v", report.Tests)
	}
}
