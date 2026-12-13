package flaky

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecheckEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil || os.Getenv("FLAKY_SKIP_E2E") != "" {
		t.Skip("go is not on PATH")
	}
	const repeats = 3
	root := filepath.Join("testdata", "mod")
	count := filepath.Join(t.TempDir(), "count")
	t.Setenv("FLAKY_COUNT_FILE", count)
	cmd := exec.CommandContext(t.Context(), "go", "test", "-json", "-count=1", "-timeout=60s", "./...")
	cmd.Dir = root
	out, _ := cmd.CombinedOutput()
	if len(out) == 0 {
		t.Fatal("original go test produced no output")
	}
	clock := &stepClock{allow: 1 + repeats*3 + 1, start: time.Unix(0, 0), budget: defaultBudget}
	report, err := Recheck(t.Context(), []io.Reader{bytes.NewBuffer(out)}, Options{
		Root:     root,
		Flags:    []string{"-timeout=60s"},
		Repeats:  repeats,
		Parallel: 1,
		Budget:   defaultBudget,
		Now:      clock.Now,
		Runner:   commandRunner{},
	})
	if err != nil {
		t.Fatalf("recheck: %v\n%s", err, out)
	}
	if report.Verdict != VerdictFail || len(report.Tests) != 5 {
		t.Fatalf("verdict %q tests %d\n%s", report.Verdict, len(report.Tests), report.Text())
	}
	byName := map[string]Item{}
	for _, it := range report.Tests {
		byName[it.Name] = it
	}
	always := byName["TestAlways"]
	half := byName["TestHalf"]
	follow := byName["TestFollow"]
	crash := byName["TestCrash"]
	later := byName["TestLater"]
	if always.Label != LabelFailing || always.Runs != repeats || always.Passed != 0 {
		t.Fatalf("always %#v\n%s", always, report.Text())
	}
	if half.Label != LabelFlaky || half.Passed == 0 || half.Failed == 0 {
		t.Fatalf("half %#v\n%s", half, report.Text())
	}
	if follow.Label != LabelPassesAlone || follow.Passed != repeats || follow.Failed != 0 {
		t.Fatalf("follow %#v\n%s", follow, report.Text())
	}
	if crash.Label != LabelFailing || crash.Runs != 1 || !strings.Contains(crash.Reason, "panic:") {
		t.Fatalf("crash %#v\n%s", crash, report.Text())
	}
	if later.Label != LabelNotRechecked || later.Runs != 0 {
		t.Fatalf("later %#v\n%s", later, report.Text())
	}
	text := report.Text()
	for _, label := range []string{LabelFailing, LabelFlaky, LabelPassesAlone, LabelNotRechecked} {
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
	if decoded.Verdict != VerdictFail {
		t.Fatalf("json verdict %q", decoded.Verdict)
	}
	if _, err := os.Stat(filepath.Join(root, "go.sum")); err == nil {
		t.Fatal("fixture module wrote go.sum")
	}
}
