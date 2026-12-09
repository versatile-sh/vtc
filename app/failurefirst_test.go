package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

const failureFirstProject = `version: 1
gates:
  check:
    steps:
      - id: t1
        run: echo t1 >> order.txt
      - id: t2
        run: echo t2 >> order.txt
      - id: t3
        run: echo t3 >> order.txt
      - id: t4
        run: echo t4 >> order.txt
      - id: t5
        run: echo t5 >> order.txt
      - id: t6
        run: echo t6 >> order.txt && exit 1
`

func failureFirstRepo(t *testing.T, header string) (string, app.Env) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"shinsoku.yml": strings.Replace(failureFirstProject, "version: 1\n", "version: 1\n"+header, 1)})
	commitAll(t, dir, ".shinsoku/\norder.txt\n")
	return dir, newEnv(t, dir)
}

func executed(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "order.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "order.txt")); err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

func runOne(t *testing.T, env app.Env, dir string, args ...string) (schema.Report, []string) {
	t.Helper()
	r := cli(t, env, append([]string{"run", "--concurrency", "1", "--json"}, args...)...)
	if r.code != app.ExitFail {
		t.Fatalf("run %v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
	}
	return runReport(t, r).Report, executed(t, dir)
}

func TestFailureFirstStartsTheStepThatFailedBeforeAndKeepsTheSet(t *testing.T) {
	dir, env := failureFirstRepo(t, "")
	plan := []string{"t1", "t2", "t3", "t4", "t5", "t6"}

	cold, order := runOne(t, env, dir)
	if !slices.Equal(order, plan) || cold.Order != "" || cold.FirstFailure == nil || cold.FirstFailure.ID != "t6" {
		t.Fatalf("with no history the plan order holds: %v order %q first %+v", order, cold.Order, cold.FirstFailure)
	}

	warm, order := runOne(t, env, dir)
	if order[0] != "t6" || len(order) != len(plan) || !slices.Equal(slices.Sorted(slices.Values(order)), plan) {
		t.Fatalf("the step that failed starts first and nothing is dropped: %v", order)
	}
	if warm.Order != schema.OrderFailureFirst || warm.FirstFailure == nil || warm.FirstFailure.ID != "t6" {
		t.Fatalf("order %q first failure %+v", warm.Order, warm.FirstFailure)
	}
	if slices.Index(order, "t6") > len(order)/3 {
		t.Fatalf("the only failing step is not in the first third of the run: %v", order)
	}
	again, second := runOne(t, env, dir)
	if !slices.Equal(second, order) || again.Order != schema.OrderFailureFirst {
		t.Fatalf("the same history gave another order: %v then %v", order, second)
	}

	off, order := runOne(t, env, dir, "--failure-first=false")
	if !slices.Equal(order, plan) || off.Order != "" {
		t.Fatalf("--failure-first=false keeps plan order: %v order %q", order, off.Order)
	}
	serial, order := runOne(t, env, dir, "--serial")
	if !slices.Equal(order, plan) || serial.Order != "" {
		t.Fatalf("--serial keeps plan order: %v order %q", order, serial.Order)
	}

	same := cli(t, env, "compare", warm.Name, off.Name)
	if same.code != app.ExitOK || !strings.Contains(same.stdout, "SAME") || strings.Contains(same.stdout, "DIFF") {
		t.Fatalf("compare of the ordered and the plan-order run: %d\n%s%s", same.code, same.stdout, same.stderr)
	}
	if len(warm.Steps) != len(off.Steps) {
		t.Fatalf("steps %d vs %d", len(warm.Steps), len(off.Steps))
	}
	for i := range warm.Steps {
		if warm.Steps[i].ID != off.Steps[i].ID || warm.Steps[i].Status != off.Steps[i].Status {
			t.Fatalf("step %d: %+v vs %+v", i, warm.Steps[i], off.Steps[i])
		}
	}
}

func TestTheConfigurationKeyTurnsFailureFirstOffAndTheFlagWinsOverIt(t *testing.T) {
	dir, env := failureFirstRepo(t, "failure-first: false\n")
	plan := []string{"t1", "t2", "t3", "t4", "t5", "t6"}
	runOne(t, env, dir)
	configured, order := runOne(t, env, dir)
	if !slices.Equal(order, plan) || configured.Order != "" {
		t.Fatalf("failure-first: false keeps plan order: %v order %q", order, configured.Order)
	}
	forced, order := runOne(t, env, dir, "--failure-first")
	if order[0] != "t6" || forced.Order != schema.OrderFailureFirst {
		t.Fatalf("--failure-first wins over the file: %v order %q", order, forced.Order)
	}
}

func TestTimeToFirstFailureIsInTheSummaryTheRecordAndTimes(t *testing.T) {
	dir, env := failureFirstRepo(t, "")
	runOne(t, env, dir)
	runOne(t, env, dir)
	text := cli(t, env, "run", "--concurrency", "1")
	if !strings.Contains(text.stderr+text.stdout, ", first failure at ") || !strings.Contains(text.stderr+text.stdout, " in t6") {
		t.Fatalf("the summary line lacks the time to first failure:\n%s%s", text.stdout, text.stderr)
	}
	report := cli(t, env, "report")
	if !strings.Contains(report.stdout, "time to first failure ") || !strings.Contains(report.stdout, "(t6)") {
		t.Fatalf("report:\n%s", report.stdout)
	}
	runs := cli(t, env, "runs", "--json")
	var list struct {
		Runs []struct {
			ID string `json:"id"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(runs.stdout), &list); err != nil || len(list.Runs) == 0 {
		t.Fatalf("runs: %v\n%s%s", err, runs.stdout, runs.stderr)
	}
	one := cli(t, env, "runs", list.Runs[0].ID, "--json")
	var rec struct {
		Order string `json:"order"`
		First *struct {
			ID   string `json:"id"`
			AtMS int64  `json:"at_ms"`
		} `json:"first_failure"`
	}
	if err := json.Unmarshal([]byte(one.stdout), &rec); err != nil || rec.First == nil || rec.First.ID != "t6" || rec.Order != schema.OrderFailureFirst {
		t.Fatalf("run record: %v %+v\n%s", err, rec, one.stdout)
	}
	times := cli(t, env, "times", "--json")
	var doc struct {
		FirstFailures []struct {
			Run   string `json:"run"`
			Step  string `json:"step"`
			Order string `json:"order"`
		} `json:"first_failures"`
	}
	if err := json.Unmarshal([]byte(times.stdout), &doc); err != nil || len(doc.FirstFailures) != 3 || doc.FirstFailures[0].Step != "t6" {
		t.Fatalf("times: %v %+v\n%s%s", err, doc, times.stdout, times.stderr)
	}
	if doc.FirstFailures[0].Order != schema.OrderFailureFirst || doc.FirstFailures[2].Order != "plan" {
		t.Fatalf("newest first, oldest in plan order: %+v", doc.FirstFailures)
	}
	if text := cli(t, env, "times"); !strings.Contains(text.stdout, "time to first failure ") {
		t.Fatalf("times:\n%s", text.stdout)
	}
}
