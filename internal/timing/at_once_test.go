package timing_test

import (
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/timing"
)

func ranAtOnce(t *testing.T, at time.Time, shards int16, seconds map[string]int64) timing.File {
	t.Helper()
	run := timing.Run{At: at, AtOnce: shards}
	for unit, s := range seconds {
		run.Units = append(run.Units, timing.Result{Unit: unit, Milliseconds: s * 1000, Pass: true})
	}
	f := timing.File{Startup: []timing.Sample{{Milliseconds: int64(max(shards, 1)) * 1000, At: at, Pass: true, AtOnce: shards}}}
	if err := f.Record(run); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestTimesOfAShardAloneAndBesideAnotherAreNotMixed(t *testing.T) {
	next, third := day.Add(time.Hour), day.Add(2*time.Hour)
	alone := ranAtOnce(t, day, 0, map[string]int64{"a": 10, "b": 20, "c": 30, "d": 40})
	for name, c := range map[string]struct {
		files []timing.File
		want  map[string]int64
		start time.Duration
	}{
		"always alone": {[]timing.File{alone, ranAtOnce(t, next, 0, map[string]int64{"a": 12})}, map[string]int64{"a": 12, "b": 20, "c": 30, "d": 40}, time.Second},
		"every spec ran beside another shard since": {[]timing.File{alone, ranAtOnce(t, next, 2, map[string]int64{"a": 15, "b": 30, "c": 45, "d": 60})},
			map[string]int64{"a": 15, "b": 30, "c": 45, "d": 60}, 2 * time.Second},
		"some specs ran beside another shard since": {[]timing.File{alone, ranAtOnce(t, next, 2, map[string]int64{"a": 15, "b": 30})},
			map[string]int64{"a": 15, "b": 30, "c": 45, "d": 60}, 2 * time.Second},
		"alone again": {[]timing.File{alone, ranAtOnce(t, next, 2, map[string]int64{"a": 20, "b": 40, "e": 100}), ranAtOnce(t, third, 0, map[string]int64{"a": 10})},
			map[string]int64{"a": 10, "b": 20, "c": 30, "d": 40, "e": 50}, time.Second},
		"three ways": {[]timing.File{alone, ranAtOnce(t, next, 2, map[string]int64{"a": 20, "b": 40}), ranAtOnce(t, third, 3, map[string]int64{"a": 30})},
			map[string]int64{"a": 30, "b": 60, "c": 90, "d": 120}, 3 * time.Second},
		"no spec ran both ways": {[]timing.File{alone, ranAtOnce(t, next, 2, map[string]int64{"e": 50})}, map[string]int64{"a": 10, "b": 20, "c": 30, "d": 40, "e": 50}, 2 * time.Second},
	} {
		all, data := merged(t, c.files...)
		like := all.LikeNewest()
		for unit, seconds := range c.want {
			if got, ok := like.Estimate(unit); !ok || got != time.Duration(seconds)*time.Second {
				t.Errorf("%s: want %ds for %s, got %v, %v", name, seconds, unit, got, ok)
			}
		}
		if got, ok := like.StartupCost(); !ok || got != c.start {
			t.Errorf("%s: want %v to start a shard, got %v, %v", name, c.start, got, ok)
		}
		if _, after := merged(t, all); string(after) != string(data) {
			t.Errorf("%s: the times that the file holds must stay as they are, got\n%s\nwant\n%s", name, after, data)
		}
	}
}

func TestASpecThatPassedSinceStaysPassedInTimesLikeTheNewest(t *testing.T) {
	f := ranAtOnce(t, day, 2, map[string]int64{"a": 10})
	for i, run := range []timing.Run{{Ended: map[string]string{"a": timing.Failed}}, {Units: []timing.Result{{Unit: "a", Milliseconds: 5000, Pass: true}}},
		{AtOnce: 2, Units: []timing.Result{{Unit: "b", Milliseconds: 10_000, Pass: true}}}} {
		run.At = day.Add(time.Duration(i+1) * time.Hour)
		if err := f.Record(run); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.LikeNewest().Ended("a"); f.Ended("a") != "" || got != "" {
		t.Errorf("a passed after it failed, got %q", got)
	}
}

func TestATimeOfAShardAloneIsWrittenAsBefore(t *testing.T) {
	if _, data := merged(t, ranAtOnce(t, day, 0, map[string]int64{"a": 1})); strings.Contains(string(data), "at_once") {
		t.Errorf("got\n%s", data)
	}
	if _, data := merged(t, ranAtOnce(t, day, 2, map[string]int64{"a": 1})); strings.Count(string(data), `"at_once":2`) != 2 {
		t.Errorf("the time of the spec and the one to start must say that two shards ran, got\n%s", data)
	}
}
