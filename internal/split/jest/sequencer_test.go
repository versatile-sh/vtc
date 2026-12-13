package jest_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/jest"
)

func TestLaunchRunsTheJestScriptUnderNodeWithNoNpxProcess(t *testing.T) {
	root := t.TempDir()
	script := filepath.Join(root, "node_modules", "jest", "bin", "jest.js")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "packages", "a")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	got := jest.Launch(child)
	if !reflect.DeepEqual(got.Argv, []string{"node", script}) || !slices.Contains(got.Path, bin) {
		t.Fatalf("launch %+v", got)
	}
	if bare := jest.Launch(t.TempDir()); !reflect.DeepEqual(bare.Argv, []string{"npx", "jest"}) || len(bare.Path) != 0 {
		t.Fatalf("no local jest: %+v", bare)
	}
}

func TestShardCommandIsOneJestProcessWithNoListingPass(t *testing.T) {
	argv, err := jest.ShardCommand([]string{"node", "/p/jest.js"}, []string{"--ci"}, 2, 4, "/tmp/seq.js", "/out/report-0.json")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"node", "/p/jest.js", "--json", "--outputFile=/out/report-0.json", "--ci", "--shard=2/4", "--testSequencer=/tmp/seq.js"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v", argv)
	}
	for _, arg := range argv {
		if arg == "npx" || arg == "--listTests" || arg == "--runTestsByPath" {
			t.Fatalf("argv starts a second process or lists separately: %v", argv)
		}
	}
	for _, bad := range [][]string{{"--listTests"}, {"src/a"}} {
		if _, err := jest.ShardCommand([]string{"node", "j"}, bad, 1, 2, "/s.js", "/r.json"); !errors.Is(err, jest.ErrInvalidInput) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
	if _, err := jest.ShardCommand([]string{"node", "j"}, nil, 3, 2, "/s.js", "/r.json"); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("index past count: %v", err)
	}
}

func TestAssignBalancesShardsByRecordedTimeAndCoversEveryFileOnce(t *testing.T) {
	sizes := map[string]int{"heavy.test.js": 10}
	ms := map[string]int64{"heavy.test.js": 8000}
	for i := range 8 {
		name := fmt.Sprintf("light%d.test.js", i)
		sizes[name] = 10
		ms[name] = 1000
	}
	dir, paths := writeFiles(t, sizes)
	opts := jest.Options{Dir: dir, Args: []string{"--ci"}, Times: recorded(t, ms), Count: 4}
	var first []byte
	seen := map[string]int{}
	for i := 1; i <= 4; i++ {
		listing := slices.Clone(paths)
		if i%2 == 0 {
			slices.Reverse(listing)
		}
		plan, keep, err := jest.Assign(opts, i, listing)
		if err != nil {
			t.Fatal(err)
		}
		raw := fmt.Appendf(nil, "%+v", plan)
		if first == nil {
			first = raw
		} else if string(raw) != string(first) {
			t.Fatalf("shard %d planned differently", i)
		}
		if plan.Predicted != 8*time.Second+jest.DefaultOverhead {
			t.Fatalf("heaviest shard %v: the 8 s file should run alone", plan.Predicted)
		}
		for _, p := range keep {
			if !filepath.IsAbs(p) || !strings.HasPrefix(p, dir) {
				t.Fatalf("kept %q is not a listed path", p)
			}
			seen[p]++
		}
	}
	if len(seen) != len(paths) {
		t.Fatalf("%d of %d files assigned", len(seen), len(paths))
	}
	for p, n := range seen {
		if n != 1 {
			t.Fatalf("%s assigned %d times", p, n)
		}
	}
	if _, _, err := jest.Assign(opts, 5, paths); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("shard past count: %v", err)
	}
}

func TestAFileJestRunsInTwoProjectsIsPlannedOnceTimedAndExpectedTwice(t *testing.T) {
	dir, paths := writeFiles(t, map[string]int{"shared.test.js": 10, "a.test.js": 10, "b.test.js": 10})
	var shared string
	for _, p := range paths {
		if strings.HasSuffix(p, "shared.test.js") {
			shared = p
		}
	}
	listing := append(slices.Clone(paths), shared)
	times := recorded(t, map[string]int64{"shared.test.js": 3000, "a.test.js": 1000, "b.test.js": 1000})
	opts := jest.Options{Dir: dir, Times: times, Count: 2}
	plan, keep, err := jest.Assign(opts, 1, listing)
	if err != nil {
		t.Fatalf("a path listed by two projects: %v", err)
	}
	if plan.Repeats["shared.test.js"] != 2 || len(plan.Files) != 3 || len(plan.Unknown) != 0 {
		t.Fatalf("plan files %v repeats %v unknown %v", plan.Files, plan.Repeats, plan.Unknown)
	}
	if plan.Predicted != 3*time.Second+jest.DefaultOverhead {
		t.Fatalf("heaviest shard %v: the recorded file should run alone", plan.Predicted)
	}
	if slices.Contains(keep, shared) && len(keep) != 1 {
		t.Fatalf("shard 1 keeps %v", keep)
	}
	runs := func(n int) []jest.Results {
		rep := jest.Results{Files: []jest.FileResult{{Path: "a.test.js", Status: jest.StatusPassed}, {Path: "b.test.js", Status: jest.StatusPassed}}}
		for range n {
			rep.Files = append(rep.Files, jest.FileResult{Path: "shared.test.js", Status: jest.StatusPassed})
		}
		return []jest.Results{rep}
	}
	if err := plan.Check(runs(2), nil); err != nil {
		t.Fatalf("both project runs: %v", err)
	}
	if err := plan.Check(runs(1), nil); !errors.Is(err, jest.ErrIncomplete) {
		t.Fatalf("one project run missing: %v", err)
	}
	if err := plan.Check(runs(3), nil); !errors.Is(err, jest.ErrIncomplete) {
		t.Fatalf("a third run: %v", err)
	}
}

func TestOnlyAShardThePlanLeftEmptyMayFindNoTests(t *testing.T) {
	dir, paths := writeFiles(t, map[string]int{"a.test.js": 10, "b.test.js": 10})
	plan, _, err := jest.Assign(jest.Options{Dir: dir, Count: 3}, 1, paths)
	if err != nil {
		t.Fatal(err)
	}
	empty := 0
	for i := 1; i <= 3; i++ {
		if plan.EmptyShard(i) {
			empty++
			if len(plan.Shards[i-1].Units) != 0 {
				t.Fatalf("shard %d has files and was called empty", i)
			}
		}
	}
	if empty != 1 {
		t.Fatalf("%d empty shards of 3 for 2 files", empty)
	}
	none, _, err := jest.Assign(jest.Options{Dir: dir, Count: 2}, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if none.EmptyShard(1) || none.EmptyShard(2) {
		t.Fatal("an empty selection was excused as an empty shard")
	}
}

func TestASequencerTheProjectConfiguresIsDetected(t *testing.T) {
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "package.json"), []byte(`{"jest":{"testEnvironment":"node"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if jest.ConfiguresSequencer(plain, nil) {
		t.Fatal("no sequencer configured, yet detected")
	}
	for name, body := range map[string]string{
		"package.json":     `{"jest":{"testSequencer":"./seq.js"}}`,
		"jest.config.ts":   "export default { testSequencer: './seq.js' }\n",
		"custom/jest.json": `{"testSequencer":"./seq.js"}`,
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{}
		if strings.HasPrefix(name, "custom/") {
			args = append(args, "--config="+name)
		}
		if !jest.ConfiguresSequencer(dir, args) {
			t.Fatalf("%s: configured sequencer not detected", name)
		}
	}
	if !jest.ConfiguresSequencer(plain, []string{`--config={"testSequencer":"./s.js"}`}) {
		t.Fatal("inline --config sequencer not detected")
	}
}

func TestAShardPlanCutsAFileLongerThanItsWorkersShareIntoOneGroupPerShard(t *testing.T) {
	sizes := map[string]int{"heavy.test.js": 10}
	ms := map[string]int64{"heavy.test.js": 16000}
	for i := range 4 {
		ms[jest.TestID("heavy.test.js", fmt.Sprintf("case %d", i))] = 4000
	}
	for i := range 12 {
		name := fmt.Sprintf("light%02d.test.js", i)
		sizes[name] = 10
		ms[name] = 1000
	}
	dir, paths := writeFiles(t, sizes)
	opts := jest.Options{Dir: dir, Times: recorded(t, ms), Count: 4, Level: jest.LevelTest, Workers: 3}
	seen := map[string]int{}
	for i := 1; i <= 4; i++ {
		plan, keep, err := jest.Assign(opts, i, paths)
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Cut["heavy.test.js"]) != 4 {
			t.Fatalf("heavy.test.js cut into %v", plan.Cut["heavy.test.js"])
		}
		groups := 0
		for _, u := range plan.Shards[i-1].Units {
			if u.Pattern != "" {
				groups++
			}
		}
		if groups != 1 {
			t.Fatalf("shard %d holds %d groups of the cut file, want 1", i, groups)
		}
		if plan.Predicted >= 16*time.Second {
			t.Fatalf("predicted %v: the cut did not break the 16 s file's floor", plan.Predicted)
		}
		for _, p := range keep {
			if strings.HasSuffix(p, "heavy.test.js") {
				t.Fatalf("shard %d runs the cut file whole", i)
			}
			seen[p]++
		}
	}
	if len(seen) != 12 {
		t.Fatalf("%d of 12 whole files assigned", len(seen))
	}
	opts.Level = jest.LevelFile
	whole, _, err := jest.Assign(opts, 1, paths)
	if err != nil || len(whole.Cut) != 0 {
		t.Fatalf("file level cut %v: %v", whole.Cut, err)
	}
}
