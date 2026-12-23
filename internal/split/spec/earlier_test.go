package spec_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func failedShard(t *testing.T) (p spec.Plan, id string, in spec.ShardInput) {
	t.Helper()
	p, id = planOf(t, 2)
	in = inputs(t, p, id)[1]
	r := resultsOf(t, in)
	r.Specs[0].Tests[0].Result = spec.Fail
	in = with(t, in, r)
	in.Record.ExitCode, in.Record.Attempt, in.Record.Commit = 1, 1, "c1"
	return p, id, in
}

func TestAnEarlierAttemptCountsOnlyForTheSameShardOfTheSameSources(t *testing.T) {
	p, id, in := failedShard(t)
	left := p.Shards[1].Specs
	if got, why := p.Earlier(id, in.Record, in); why != "" || !slices.Equal(got.Paths(), left[1:]) || got.Specs[0].FromAttempt != 1 {
		t.Fatalf("got %+v, %q", got, why)
	}
	edit := func(change func(*spec.Results)) func(*testing.T, *spec.Record, *spec.ShardInput) {
		return func(t *testing.T, _ *spec.Record, in *spec.ShardInput) {
			t.Helper()
			r := resultsOf(t, *in)
			change(&r)
			*in = with(t, *in, r)
		}
	}
	for want, change := range map[string]func(*testing.T, *spec.Record, *spec.ShardInput){
		"no such record":                    func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Err = errors.New("no such record") },
		"ran another plan":                  func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Record.Plan = "x" },
		"it is shard 0 and this is shard 1": func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Record.Shard = 0 },
		"it ran the commit c1":              func(_ *testing.T, now *spec.Record, _ *spec.ShardInput) { now.Commit = "c2" },
		"is not known (fix: ":               func(_ *testing.T, now *spec.Record, _ *spec.ShardInput) { now.Commit = "" },
		"that it ran":                       func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Record.Commit = "" },
		"other uncommitted changes":         func(_ *testing.T, now *spec.Record, _ *spec.ShardInput) { now.Tree = "t2" },
		"than this tree has (fix: ":         func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Record.Tree = "t1" },
		"wrote no results":                  func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Results = nil },
		"are not the ones its record names": func(_ *testing.T, _ *spec.Record, in *spec.ShardInput) { in.Results = append(in.Results, ' ') },
		"it exited 3 and names no failed": func(t *testing.T, _ *spec.Record, in *spec.ShardInput) {
			t.Helper()
			in.Record.ExitCode = 3
			edit(func(r *spec.Results) { r.Specs[0].Tests[0].Result = spec.Pass })(t, nil, in)
		},
		"does not prove what it ran: no result of": edit(func(r *spec.Results) { r.Problems = []string{"no result of s01.py"} }),
		"twice": edit(func(r *spec.Results) { r.Specs = append(r.Specs, r.Specs[1]) }),
	} {
		_, _, in := failedShard(t)
		now := in.Record
		change(t, &now, &in)
		if got, why := p.Earlier(id, now, in); !strings.Contains(why, want) || len(got.Specs) != 0 {
			t.Errorf("want nothing carried because %q, got %v, %q", want, got.Paths(), why)
		}
	}
}

func TestOnlyWhatPassedIsCarried(t *testing.T) {
	p, id := planOf(t, 1)
	in := inputs(t, p, id)[0]
	in.Record.ExitCode, in.Record.Attempt, in.Record.Commit = 1, 2, "c1"
	r := resultsOf(t, in)
	order := r.Paths()
	r.Specs = append(r.Specs[:3:3], spec.SpecResult{Path: "s09.py", FromAttempt: 1, Tests: []spec.TestResult{{Name: "t", Result: spec.Pass}}})
	r.Specs[0].Tests[0].Attempts = []string{"failed", "passed"}
	r.Specs[1].Tests[0].Result = spec.Fail
	r.Specs[2].Error = "did not compile"
	r.NotRun = spec.StoppedAfter(2, order[3:])
	got, why := p.Earlier(id, in.Record, with(t, in, r))
	if why != "" || !slices.Equal(got.Paths(), []string{order[0], "s09.py"}) || got.Specs[0].FromAttempt != 2 || got.Specs[1].FromAttempt != 1 || got.NotRun != nil {
		t.Errorf("a flaky spec passed, a failed, a broken and a waiting one did not, and a carried one keeps its attempt: %+v, %q", got, why)
	}
}

func TestARerunAndItsEarlierAttemptAreOneShardToTheCheck(t *testing.T) {
	p, id, in := failedShard(t)
	first := resultsOf(t, in)
	first.RunnerVersion, first.Browser = "1.2", &spec.Browser{Name: "electron"}
	passed, why := p.Earlier(id, in.Record, with(t, in, first))
	if why != "" {
		t.Fatal(why)
	}
	again := spec.Results{Runner: spec.Name, RunnerVersion: "1.2", Specs: []spec.SpecResult{{Path: first.Specs[0].Path, Tests: []spec.TestResult{{Name: "works", Result: spec.Pass}}}}}
	shards := inputs(t, p, id)
	shards[1] = with(t, shards[1], again.Join(passed))
	v := p.Check(id, shards)
	if !v.OK() || v.Carried != 1 || len(v.Specs) != 4 {
		t.Fatalf("got %+v", v)
	}
	if md := v.Markdown(); !strings.Contains(md, "every planned spec ran exactly once") || !strings.Contains(md, "1 spec passed in an earlier attempt at its shard and did not run again.") {
		t.Errorf("summary:\n%s", md)
	}
	if none := (spec.Results{Runner: spec.Name, Specs: []spec.SpecResult{}}).Join(passed); none.RunnerVersion != "1.2" || none.Browser == nil || !slices.Equal(none.Paths(), passed.Paths()) {
		t.Errorf("with nothing left to run the shard is what passed before: %+v", none)
	}
	broken := spec.Broken(spec.Name, errors.New("wrote nothing")).Join(passed)
	if !slices.Equal(broken.Paths(), passed.Paths()) || !broken.Failed() {
		t.Errorf("a rerun that broke fails and keeps what passed before: %+v", broken)
	}
	again.RunnerVersion = "1.3"
	if got := again.Join(passed); len(got.Problems) != 1 || !strings.Contains(got.Problems[0], "version 1.3 of the runner ran in this attempt and version 1.2 in the earlier one (fix: ") {
		t.Errorf("two versions of the runner in one shard are a problem: %q", got.Problems)
	}
	again.Specs[0].Path = passed.Specs[0].Path
	if got := again.Join(passed); len(got.Specs) != 1 || got.Specs[0].FromAttempt != 0 {
		t.Errorf("a spec that ran although it had passed counts once, as it ran now: %+v", got.Specs)
	}
}

func TestTheLastAttemptAtAShardCounts(t *testing.T) {
	p, id := planOf(t, 2)
	at := func(shard, attempt int, change func(*spec.ShardInput, *spec.Results)) spec.ShardInput {
		in := inputs(t, p, id)[shard]
		in.Name, in.Record.Attempt = fmt.Sprintf("shard_%d_attempt_%d", shard, attempt), attempt
		r := resultsOf(t, in)
		if change != nil {
			change(&in, &r)
		}
		return with(t, in, r)
	}
	failed := func(in *spec.ShardInput, r *spec.Results) {
		in.Record.ExitCode, r.Specs[0].Tests[0].Result = 1, spec.Fail
	}
	planned := func(in *spec.ShardInput, _ *spec.Results) { in.Record.Plan, in.Record.Run = "before", "before" }
	died := spec.ShardInput{Name: "died", Err: errors.New("no record.json")}
	for name, c := range map[string]struct {
		shards   []spec.ShardInput
		replaced int
		why      string
	}{
		"a failed shard that passed when it ran again":     {shards: []spec.ShardInput{at(0, 1, nil), at(1, 1, failed), at(1, 2, nil)}, replaced: 1},
		"the last attempt comes first":                     {shards: []spec.ShardInput{at(1, 3, nil), at(1, 2, failed), at(1, 1, failed), at(0, 1, nil)}, replaced: 2},
		"a last attempt that failed":                       {shards: []spec.ShardInput{at(0, 1, nil), at(1, 1, nil), at(1, 2, failed)}, replaced: 1, why: "shard 1 exited 1"},
		"every shard planned and run again":                {shards: []spec.ShardInput{at(0, 1, planned), at(1, 1, planned), at(0, 2, nil), at(1, 2, nil)}, replaced: 2},
		"an attempt that died and another that did not":    {shards: []spec.ShardInput{at(0, 1, nil), died, at(1, 2, nil)}, replaced: 1},
		"a shard whose last attempt left only a folder":    {shards: []spec.ShardInput{at(0, 2, nil), died}, why: "died holds no readable record"},
		"a folder with no record in a first attempt":       {shards: []spec.ShardInput{at(0, 1, nil), at(1, 1, nil), died}, why: "died holds no readable record"},
		"a shard of another plan in the last attempt":      {shards: []spec.ShardInput{at(0, 1, nil), at(1, 2, planned)}, why: "ran another plan"},
		"two records of one attempt":                       {shards: []spec.ShardInput{at(0, 1, nil), at(1, 2, nil), at(1, 2, nil)}, why: "a second record of shard 1"},
		"two records that name no attempt":                 {shards: []spec.ShardInput{at(0, 1, nil), at(1, 0, nil), at(1, 0, nil)}, why: "a second record of shard 1"},
		"a record that names no attempt and one that does": {shards: []spec.ShardInput{at(0, 1, nil), at(1, 0, nil), at(1, 2, nil)}, why: "a second record of shard 1"},
	} {
		v := p.Check(id, c.shards)
		why := strings.Join(slices.Concat(v.Incomplete, v.Failures), "\n")
		if v.OK() != (c.why == "") || !strings.Contains(why, c.why) || len(v.Replaced) != c.replaced || len(v.Earlier()) != min(c.replaced, 1) {
			t.Errorf("%s: want %d replaced and %q, got %q and %q", name, c.replaced, c.why, v.Replaced, why)
		}
		for _, folder := range v.Replaced {
			if named := strings.ReplaceAll(folder, "_", `\_`); !strings.Contains(v.Earlier()[0], folder) || !strings.Contains(v.Markdown(), named) {
				t.Errorf("%s: the log and the summary name the folder %s that they leave out, got %q\n%s", name, folder, v.Earlier(), v.Markdown())
			}
		}
	}
}

func TestMediaOfAnEarlierAttemptTakesNoOtherPlace(t *testing.T) {
	from, to := t.TempDir(), filepath.Join(t.TempDir(), "0")
	write(t, from, map[string]string{"results-files/videos/a.mp4": "one", "results-files/screenshots/a/1.png": "shot", "results-files/attempt-1/videos/b.mp4": "older", "record.json": "{}"})
	write(t, to, map[string]string{"results-files/videos/a.mp4": "two"})
	write(t, filepath.Dir(from), map[string]string{"outside.mp4": "secret"})
	links := runtime.GOOS != "windows"
	if links {
		if err := os.Symlink(filepath.Join(from, "record.json"), filepath.Join(from, "results-files", "link.png")); err != nil {
			t.Fatal(err)
		}
	}
	shots := []spec.Screenshot{{Path: "results-files/screenshots/a/1.png", Name: "one"}, {Path: "results-files/screenshots/a/gone.png"}, {Path: "../outside.mp4"}, {Path: "results-files/link.png"}}
	given := spec.Results{Specs: []spec.SpecResult{
		{Path: "a", FromAttempt: 2, Video: "results-files/videos/a.mp4", Screenshots: shots},
		{Path: "b", FromAttempt: 1, Video: "results-files/attempt-1/videos/b.mp4"},
		{Path: "c", FromAttempt: 1, Video: "results-files/../../outside.mp4"},
		{Path: "d", FromAttempt: 1},
	}}
	got, err := given.CopyMedia(from, to)
	if err != nil {
		t.Fatal(err)
	}
	a := got.Specs[0]
	if a.Video != "results-files/attempt-2/videos/a.mp4" || len(a.Screenshots) != 1 || a.Screenshots[0].Path != "results-files/attempt-2/screenshots/a/1.png" || a.Screenshots[0].Name != "one" ||
		got.Specs[1].Video != "results-files/attempt-1/videos/b.mp4" || got.Specs[2].Video != "" || got.Specs[3].Video != "" {
		t.Errorf("got %+v", got.Specs)
	}
	for name, want := range map[string]string{"results-files/videos/a.mp4": "two", "results-files/attempt-2/videos/a.mp4": "one", "results-files/attempt-2/screenshots/a/1.png": "shot", "results-files/attempt-1/videos/b.mp4": "older"} {
		if body, err := os.ReadFile(filepath.Join(to, filepath.FromSlash(name))); err != nil || string(body) != want {
			t.Errorf("%s: want %q, got %q, %v", name, want, body, err)
		}
	}
	var copied []string
	if err := filepath.WalkDir(to, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			copied = append(copied, path)
		}
		return err
	}); err != nil || len(copied) != 4 {
		t.Errorf("only media of the specs is copied: %v, %v", copied, err)
	}
	if given.Specs[0].Video != "results-files/videos/a.mp4" {
		t.Error("the results that were given must not change")
	}
	if _, err := (spec.Results{}).CopyMedia("", to); err != nil {
		t.Errorf("a shard with nothing to carry needs no folder: %v", err)
	}
}
