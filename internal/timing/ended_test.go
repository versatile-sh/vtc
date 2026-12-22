package timing_test

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/timing"
)

var day = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func ran(t *testing.T, at time.Time, ended map[string]string, passed ...string) timing.File {
	t.Helper()
	run := timing.Run{At: at, Ended: ended}
	for _, unit := range passed {
		run.Units = append(run.Units, timing.Result{Unit: unit, Milliseconds: 1000, Pass: true})
	}
	var f timing.File
	if err := f.Record(run); err != nil {
		t.Fatal(err)
	}
	return f
}

func merged(t *testing.T, files ...timing.File) (timing.File, []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "times.json")
	var m timing.Merger
	for i, f := range files {
		if err := timing.Write(path, f); err != nil {
			t.Fatal(err)
		}
		read, err := timing.Read(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Add(read); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
	}
	out := m.File()
	data, err := out.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return out, data
}

func TestTheNewestRunSaysHowAUnitEnded(t *testing.T) {
	failed := map[string]string{"a": timing.Failed}
	for name, c := range map[string]struct {
		files []timing.File
		want  string
	}{
		"a failed run":                 {[]timing.File{ran(t, day, failed)}, timing.Failed},
		"a flaky run":                  {[]timing.File{ran(t, day, map[string]string{"a": timing.Flaky}, "a")}, timing.Flaky},
		"passed after it failed":       {[]timing.File{ran(t, day, failed), ran(t, day.Add(time.Hour), nil, "a")}, ""},
		"passed later with no time":    {[]timing.File{ran(t, day, failed), ran(t, day.Add(time.Hour), map[string]string{"a": timing.Passed})}, ""},
		"failed after it passed":       {[]timing.File{ran(t, day, nil, "a"), ran(t, day.Add(time.Hour), failed)}, timing.Failed},
		"failed after it was flaky":    {[]timing.File{ran(t, day, map[string]string{"a": timing.Flaky}, "a"), ran(t, day.Add(time.Hour), failed)}, timing.Failed},
		"failed and flaky at one time": {[]timing.File{ran(t, day, map[string]string{"a": timing.Flaky}, "a"), ran(t, day, failed)}, timing.Failed},
		"not in the last run":          {[]timing.File{ran(t, day, failed), ran(t, day.Add(time.Hour), nil, "b")}, timing.Failed},
		"never failed":                 {[]timing.File{ran(t, day, nil, "a")}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, data := merged(t, c.files...)
			if ended := got.Ended("a"); ended != c.want {
				t.Errorf("ended %q, want %q\n%s", ended, c.want, data)
			}
			if len(c.files) == 2 {
				if _, other := merged(t, c.files[1], c.files[0]); !bytes.Equal(data, other) {
					t.Errorf("another order gave another file:\n%s\n%s", data, other)
				}
			}
			again, twice := merged(t, append(c.files, got)...)
			if !bytes.Equal(data, twice) {
				t.Errorf("merging the result again changed it (%q):\n%s\n%s", again.Ended("a"), data, twice)
			}
		})
	}
}

func TestAFailedRunLeavesTheEstimateAlone(t *testing.T) {
	passed, _ := merged(t, ran(t, day, nil, "a"))
	after, _ := merged(t, passed, ran(t, day.Add(time.Hour), map[string]string{"a": timing.Failed, "b": timing.Failed}))
	was, _ := passed.Estimate("a")
	now, known := after.Estimate("a")
	if !known || now != was {
		t.Errorf("the estimate moved from %s to %s", was, now)
	}
	if d, known := after.Estimate("b"); known {
		t.Errorf("a unit that only failed has the time %s", d)
	}
}

func TestAFileWithoutEndsKeepsItsBytes(t *testing.T) {
	if _, data := merged(t, ran(t, day, nil, "a")); bytes.Contains(data, []byte("last")) {
		t.Errorf("a unit that passed needs no last:\n%s", data)
	}
}
