package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

const plantedValue = "s3cr3t-planted-value"

func TestTakeEnvRemovesTheProfileFolderFromWhatStepsSee(t *testing.T) {
	dir, environ := takeEnv([]string{"PATH=/bin", profileVar + "=/tmp/a", "HOME=/h", profileVar + "=/tmp/b"}, profileVar)
	if dir != "/tmp/b" || strings.Join(environ, " ") != "PATH=/bin HOME=/h" {
		t.Fatalf("takeEnv = %q %q", dir, environ)
	}
	same := []string{"PATH=/bin"}
	if dir, environ := takeEnv(same, profileVar); dir != "" || len(environ) != 1 {
		t.Fatalf("takeEnv without the variable = %q %q", dir, environ)
	}
}

func TestHintsAndProfileOffCostNothing(t *testing.T) {
	env := Env{}
	report := schema.Report{WallMS: 60_000}
	var stderr bytes.Buffer
	allocs := testing.AllocsPerRun(100, func() {
		seen := watchResults(env)
		afterRun(t.Context(), env, report, seen, &stderr)
	})
	if allocs != 0 || stderr.Len() != 0 {
		t.Fatalf("hints and profile off: %v allocations, stderr %q; they must cost nothing", allocs, stderr.String())
	}
}

func TestARunOfTenSecondsPrintsOneHintLineOnStderr(t *testing.T) {
	seen := watchResults(Env{Hints: true})
	if seen == nil {
		t.Fatal("hints on, but no results are watched")
	}
	seen.add("unit", port.ShardResults{Times: map[string]time.Duration{
		"m/a": 20 * time.Second, "m/a TestBig": 12 * time.Second, "m/a TestOne": time.Second, "m/a TestTwo": time.Second,
	}})
	report := schema.Report{WallMS: 20_000, Steps: []schema.StepRun{{ID: "unit", Splitter: "gotest", Status: schema.StatusPassed, WallMS: 20_000, UserCPUMS: 19_000}}}
	var stderr bytes.Buffer
	afterRun(t.Context(), Env{Hints: true}, report, seen, &stderr)
	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "shinsoku hint: 3 slow tests take 70% of the test time") || !strings.HasSuffix(lines[0], "for details") {
		t.Fatalf("stderr %q, want one hint line", stderr.String())
	}
	if watchResults(Env{Hints: true, Profile: "p"}) != nil {
		t.Fatal("a profiled run also printed a hint")
	}
}

func TestWriteProfileReadsTheLastRunAndHoldsNoSecret(t *testing.T) {
	dir := t.TempDir()
	environ := []string{"SECRET=" + plantedValue}
	env := Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 2, Registry: DefaultRegistry(environ)}
	store := env.store()
	run, err := store.Create("20261201T100000Z-abc-parallel")
	if err != nil {
		t.Fatal(err)
	}
	stream := `{"Action":"run","Package":"m/a","Test":"TestX"}` + "\n" +
		`{"Action":"pass","Package":"m/a","Test":"TestX","Elapsed":1.5}` + "\n" +
		`{"Action":"pass","Package":"m/a","Elapsed":2}` + "\n"
	if err := os.MkdirAll(filepath.Join(run.Path, "steps"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.Path, "steps", "unit.json"), []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	report := schema.Report{Schema: schema.Version, Name: run.Name, Gate: "check", Status: schema.StatusPassed, WallMS: 3_000, Steps: []schema.StepRun{{
		ID: "unit", Splitter: "gotest", Status: schema.StatusPassed, WallMS: 3_000, Results: "steps/unit.json",
		Run: []string{"sh", "-c", "export TOKEN=" + plantedValue + " && go test ./..."},
	}}}
	if err := store.Save(run, report); err != nil {
		t.Fatal(err)
	}
	out, r, err := writeProfile(t.Context(), env, "prof", 5, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "prof" || len(r.Tests) != 1 || r.Tests[0].Name != "m/a.TestX" || r.Tests[0].MS != 1_500 {
		t.Fatalf("profile %q: tests %+v, want m/a.TestX at 1.5s", out, r.Tests)
	}
	for _, name := range []string{profileJSON, profileMarkdown} {
		data, err := os.ReadFile(filepath.Join(dir, "prof", name))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte(plantedValue)) {
			t.Fatalf("%s holds a secret:\n%s", name, data)
		}
	}
}

func TestParseProfileKeepsRunFlagsForTheRun(t *testing.T) {
	o, rest, err := parseProfile([]string{"--top", "3", "--runs=7", "--rerun", "0", "--affected", "--out", "p", "unit", "--last=false", "--prompt", "--cwd", "sub"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.prompt || o.top != 3 || o.runs != 7 || o.rerun != 0 || o.out != "p" || o.last || o.cwd != "sub" || strings.Join(rest, " ") != "--affected unit" {
		t.Fatalf("parseProfile = %+v %q", o, rest)
	}
	if !wantsJSON([]string{"unit", "--json"}) || wantsJSON([]string{"--json=false"}) || wantsJSON([]string{"json"}) {
		t.Fatal("wantsJSON does not follow the run's --json flag, which keeps the profile lines off a JSON stdout")
	}
	if _, _, err := parseProfile([]string{"--top", "0"}); err == nil {
		t.Fatal("--top 0 was accepted")
	}
}
