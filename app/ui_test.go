package app_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/tui/term"
)

var (
	timings = regexp.MustCompile(`\b\d+(\.\d+)?(ms|µs|s)\b|\b\d+m\d+s\b`)
	runName = regexp.MustCompile(`\.shinsoku/runs/\S+|report \d{4}\S+`)
)

func normalized(r result) string {
	return runName.ReplaceAllString(timings.ReplaceAllString("stdout:\n"+r.stdout+"stderr:\n"+r.stderr, "<t>"), "<run>")
}

func TestStreamOutputIsUnchangedByTheInterface(t *testing.T) {
	dir := setup(t)
	env := newEnv(t, dir)
	want := cli(t, env, "run", "--concurrency", "1")
	golden := filepath.Join("testdata", "stream-run.golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(golden, []byte(normalized(want)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := normalized(want); got != string(data) {
		t.Fatalf("the stream output changed\ngot:\n%s\nwant:\n%s", got, data)
	}
	for _, ui := range []string{"stream", "auto"} {
		if got := normalized(cli(t, env, "run", "--concurrency", "1", "--ui", ui)); got != string(data) {
			t.Fatalf("--ui %s differs from the default\n%s", ui, got)
		}
	}
}

func TestUIFlagIsValidatedAndTUIFallsBackToStream(t *testing.T) {
	env := newEnv(t, setup(t))
	if r := cli(t, env, "run", "--ui", "fancy"); r.code != app.ExitUsage || !strings.Contains(r.stderr, `--ui "fancy": use auto, tui or stream`) {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
	pipedReason, jsonReason := "stdin and stdout must both be terminals", "--json writes the report to stdout"
	if !term.Available {
		pipedReason, jsonReason = "this platform has no interactive interface", "this platform has no interactive interface"
	}
	r := cli(t, env, "run", "--concurrency", "1", "--ui=tui")
	if r.code != app.ExitOK || !strings.Contains(r.stderr, "--ui=tui unavailable ("+pipedReason+"), using --ui=stream") {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, "start    build") {
		t.Fatalf("the fallback did not stream:\n%s", r.stdout)
	}
	if j := cli(t, env, "run", "--json", "--ui=tui"); j.code != app.ExitOK || !strings.Contains(j.stderr, jsonReason) {
		t.Fatalf("%d %s", j.code, j.stderr)
	}
}
