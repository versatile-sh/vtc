package app

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func TestTheWayLineSaysWhatWasCutAndWhyAndNothingWithoutACut(t *testing.T) {
	if got := wayLine(nil) + wayLine(&port.Way{Plain: time.Second}); got != "" {
		t.Fatalf("%q", got)
	}
	w := &port.Way{Plain: 7 * time.Second, Expected: 3500 * time.Millisecond, Took: 3600 * time.Millisecond, Cut: []port.CutPackage{{Name: "m/a", Processes: 4, Recorded: 6900 * time.Millisecond}}}
	if got, want := wayLine(w), "cut m/a (6.9s alone) into 4 processes, because one process per package would take 7.0s by the recorded times: expected 3.5s, took 3.6s"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	for _, n := range []string{"m/b", "m/c", "m/d", "m/e"} {
		w.Cut = append(w.Cut, port.CutPackage{Name: n, Processes: 2, Recorded: time.Second})
	}
	if got, want := wayLine(w), "cut m/a (6.9s alone) into 4 processes, m/b (1.0s alone) into 2 processes, m/c (1.0s alone) into 2 processes, 2 more, because one process per package would take 7.0s by the recorded times: expected 3.5s, took 3.6s"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

func TestACutIsReportedBesideTheResultsAndReadOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the vxtest engine does not run on Windows (vxengine.Find)")
	}
	dir := t.TempDir()
	engine, results := filepath.Join(dir, "vxtest"), filepath.Join(dir, "results.json")
	script := "#!/bin/sh\nprintf '%s ' \"$@\" >" + filepath.Join(dir, "args") + "\nwhile [ $# -gt 0 ]; do\n\t[ \"$1\" = -split-report ] && printf '{\"schema\":\"vxtest.split/1\",\"plain_seconds\":7,\"split\":[{\"package\":\"m/a\",\"processes\":3}]}' >\"$2\"\n\tshift\ndone\n" +
		"echo '{\"Action\":\"pass\",\"Package\":\"m/a\",\"Elapsed\":1}'\n"
	if err := os.WriteFile(engine, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(words ...string) string {
		t.Helper()
		f, err := os.Create(results)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		env := Env{Now: time.Now, Dir: dir, Environ: []string{"VTC_VXTEST=" + engine, "XDG_CACHE_HOME=" + dir, "PATH=" + os.Getenv("PATH"), resultsVar + "=" + results}}
		if code := goTestCmd(t.Context(), env, append([]string{gotestsplit.EngineWord}, append(words, "-json", "-count=1", "m/a")...), f, io.Discard); code != 0 {
			t.Fatalf("code %d", code)
		}
		args, err := os.ReadFile(filepath.Join(dir, "args"))
		if err != nil {
			t.Fatal(err)
		}
		return string(args)
	}
	collect := func() *port.Way {
		c := &collector{env: Env{Dir: dir, Registry: Registry{Splitters: map[string]port.Splitter{gotestsplit.Name: gotestsplit.Splitter{}}}}}
		got, ok := c.collect(port.Step{ID: "test#1", SplitOf: "test", Splitter: gotestsplit.Name}, results, filepath.Join(dir, "log"))
		if !ok {
			t.Fatal("no results")
		}
		return got.Way
	}
	if args := run(); strings.Contains(args, "-split") || collect() != nil {
		t.Fatalf("args %q: a cut nobody allowed", args)
	}
	if args := run(gotestsplit.CutWord); !strings.Contains(args, "-split=auto -split-report "+results+gotestsplit.WaySuffix) {
		t.Fatalf("args %q", args)
	}
	if w := collect(); w == nil || len(w.Cut) != 1 || w.Cut[0].Processes != 3 {
		t.Fatalf("way %+v", w)
	}
	if collect() != nil {
		t.Fatal("the report of one run counts for the next")
	}
}
