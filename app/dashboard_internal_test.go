package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

func TestReportHTMLWritesAnOfflinePageAndASummary(t *testing.T) {
	dir := t.TempDir()
	environ := []string{"SECRET=" + plantedValue}
	env := Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 2, Registry: DefaultRegistry(environ)}
	store := env.store()
	run, err := store.Create("20261201T100000Z-abc-parallel")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(run.Path, "steps"), 0o750); err != nil {
		t.Fatal(err)
	}
	stream := `{"Action":"pass","Package":"m/a","Test":"TestX","Elapsed":1.5}` + "\n" + `{"Action":"pass","Package":"m/a","Elapsed":2}` + "\n"
	if err := os.WriteFile(filepath.Join(run.Path, "steps", "unit.json"), []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	report := schema.Report{Schema: schema.Version, Name: run.Name, Gate: "check", Status: schema.StatusPassed, WallMS: 3_000, Steps: []schema.StepRun{{
		ID: "unit", Splitter: "gotest", Status: schema.StatusPassed, WallMS: 3_000, Results: "steps/unit.json",
		Run: []string{"sh", "-c", "export TOKEN=" + plantedValue},
	}}}
	if err := store.Save(run, report); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if err := writeDashboard(env, "out", 5, &stdout); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "out/report.html (1 runs)") {
		t.Fatalf("stdout %q", stdout.String())
	}
	page, err := os.ReadFile(filepath.Join(dir, "out", dashboardFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(page, []byte(`"name":"m/a.TestX"`)) || bytes.Contains(page, []byte(plantedValue)) {
		t.Fatal("report.html lacks the test or holds a secret")
	}
	if _, err := os.Stat(filepath.Join(dir, "out", summaryFile)); err != nil {
		t.Fatal(err)
	}
}
