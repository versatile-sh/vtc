//go:build jestbench

package jest_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/split/jest"
	"github.com/versatile-sh/shinsoku/timing"
)

type timed struct {
	wall time.Duration
	work time.Duration
	res  jest.Results
}

func benchRun(t *testing.T, dir string, argv []string, env []string) timed {
	t.Helper()
	out := filepath.Join(t.TempDir(), "r.json")
	full := slices.Insert(slices.Clone(argv), 2, "--json", "--outputFile="+out)
	cmd := exec.CommandContext(t.Context(), full[0], full[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	start := time.Now()
	runErr := cmd.Run()
	wall := time.Since(start)
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("%v: %v %v", full, runErr, err)
	}
	res, err := jest.ParseResults(dir, raw)
	if err != nil {
		t.Fatal(err)
	}
	var work time.Duration
	for _, f := range res.Files {
		work += f.Duration()
	}
	return timed{wall: wall, work: work, res: res}
}

func medianOf(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[len(s)/2]
}

type shardCmd func(i int) []string

func worstShard(t *testing.T, dir string, k, reps int, env []string, cmdOf shardCmd) (wall, work time.Duration) {
	t.Helper()
	for i := 1; i <= k; i++ {
		var walls, works []time.Duration
		for range reps {
			r := benchRun(t, dir, cmdOf(i), env)
			walls = append(walls, r.wall)
			works = append(works, r.work)
		}
		wall = max(wall, medianOf(walls))
		work = max(work, medianOf(works))
	}
	return wall, work
}

func TestBench(t *testing.T) {
	dir := os.Getenv("SHINSOKU_JEST_BENCH_DIR")
	if dir == "" {
		t.Fatal("set SHINSOKU_JEST_BENCH_DIR to a Jest project with its dependencies installed")
	}
	reps, _ := strconv.Atoi(os.Getenv("SHINSOKU_JEST_BENCH_REPS"))
	if reps == 0 {
		reps = 3
	}
	var env []string
	if tz := os.Getenv("SHINSOKU_JEST_BENCH_ENV"); tz != "" {
		env = strings.Fields(tz)
	}
	args := strings.Fields(os.Getenv("SHINSOKU_JEST_BENCH_ARGS"))
	tests, err := jest.New(jest.Exec())
	if err != nil {
		t.Fatal(err)
	}

	listStart := time.Now()
	files, err := tests.List(t.Context(), dir, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("listing: %d files in %v", len(files), time.Since(listStart))

	base := append([]string{"npx", "jest"}, args...)
	var all []timed
	store := timing.File{}
	for i := range 5 {
		r := benchRun(t, dir, base, env)
		all = append(all, r)
		if err := store.Record(jest.Timings(time.Unix(int64(1000+i), 0), true, r.res)); err != nil {
			t.Fatal(err)
		}
	}
	tests1 := 0
	for _, f := range all[0].res.Files {
		tests1 += len(f.Tests)
	}
	t.Logf("unsplit: %d files, %d tests, median wall %v, median work %v", len(files), tests1,
		medianOf(durations(all, func(x timed) time.Duration { return x.wall })),
		medianOf(durations(all, func(x timed) time.Duration { return x.work })))

	one := append(slices.Clone(base), "--runTestsByPath", files[0].Path)
	var oneWall, oneWork []time.Duration
	for range reps {
		r := benchRun(t, dir, one, env)
		oneWall, oneWork = append(oneWall, r.wall), append(oneWork, r.work)
	}
	n := time.Duration(len(files))
	allWall := medianOf(durations(all, func(x timed) time.Duration { return x.wall }))
	allWork := medianOf(durations(all, func(x timed) time.Duration { return x.work }))
	fixed := medianOf(oneWall) - medianOf(oneWork)
	gap := (allWall - medianOf(oneWall) - (allWork - medianOf(oneWork))) / (n - 1)
	t.Logf("startup of one jest process (wall - file time, one file): %v; per-file gap outside the file times: %v", fixed, gap)

	for _, k := range []int{2, 4, 8} {
		planStart := time.Now()
		plan, err := tests.Plan(t.Context(), jest.Options{Dir: dir, Args: args, Times: store, Count: k})
		if err != nil {
			t.Fatal(err)
		}
		planned := time.Since(planStart)
		buildStart := time.Now()
		if _, err := jest.Build(jest.Options{Dir: dir, Args: args, Files: files, Times: store, Count: k}); err != nil {
			t.Fatal(err)
		}
		built := time.Since(buildStart)
		blind, err := jest.Build(jest.Options{Dir: dir, Args: args, Files: files, Count: k})
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name string
			plan *jest.Plan
		}{{"timed", &plan}, {"size", &blind}}
		for _, c := range cases {
			wall, work := time.Duration(0), time.Duration(0)
			for i := 1; i <= k; i++ {
				w, k2 := runShard(t, dir, *c.plan, i, reps, env, base)
				wall, work = max(wall, w), max(work, k2)
			}
			t.Logf("k=%d %s: predicted %v real-max-work %v real-max-wall %v (plan %v, build %v, method %s)",
				k, c.name, c.plan.Predicted, work, wall, planned, built, c.plan.Method)
		}
		wall, work := worstShard(t, dir, k, reps, env, func(i int) []string {
			return append(slices.Clone(base), fmt.Sprintf("--shard=%d/%d", i, k))
		})
		t.Logf("k=%d jest --shard: real-max-work %v real-max-wall %v", k, work, wall)
	}
}

func durations(xs []timed, f func(timed) time.Duration) []time.Duration {
	out := make([]time.Duration, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

func runShard(t *testing.T, dir string, plan jest.Plan, i, reps int, env []string, base []string) (time.Duration, time.Duration) {
	t.Helper()
	invs := plan.Shards[i-1].Invocations()
	var walls, works []time.Duration
	for range reps {
		var w, k time.Duration
		for _, inv := range invs {
			argv := append(slices.Clone(base), "--runTestsByPath")
			if inv.Pattern != "" {
				argv = slices.Insert(argv, len(argv)-1, "--testNamePattern="+inv.Pattern)
			}
			argv = append(argv, inv.Files...)
			r := benchRun(t, dir, argv, env)
			w += r.wall
			k += r.work
		}
		walls, works = append(walls, w), append(works, k)
	}
	return medianOf(walls), medianOf(works)
}

func TestBenchCut(t *testing.T) {
	dir := os.Getenv("SHINSOKU_JEST_BENCH_CUTDIR")
	if dir == "" {
		t.Fatal("set SHINSOKU_JEST_BENCH_CUTDIR to a Jest project with one dominating file")
	}
	reps, _ := strconv.Atoi(os.Getenv("SHINSOKU_JEST_BENCH_REPS"))
	if reps == 0 {
		reps = 3
	}
	base := []string{"npx", "jest", "--runInBand", "--coverage=false"}
	tests, err := jest.New(jest.Exec())
	if err != nil {
		t.Fatal(err)
	}
	var store timing.File
	for i := range 5 {
		r := benchRun(t, dir, base, nil)
		if err := store.Record(jest.Timings(time.Unix(int64(1000+i), 0), true, r.res)); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []int{2, 4, 8} {
		for _, level := range []string{jest.LevelFile, jest.LevelTest} {
			plan, err := tests.Plan(t.Context(), jest.Options{Dir: dir, Args: base[2:], Times: store, Count: k, Level: level})
			if err != nil {
				t.Fatal(err)
			}
			var wall, work time.Duration
			for i := 1; i <= k; i++ {
				w, k2 := runShard(t, dir, plan, i, reps, nil, base)
				wall, work = max(wall, w), max(work, k2)
			}
			t.Logf("k=%d %s: cut %d files, predicted %v real-max-work %v real-max-wall %v", k, level, len(plan.Cut), plan.Predicted, work, wall)
		}
	}
}
