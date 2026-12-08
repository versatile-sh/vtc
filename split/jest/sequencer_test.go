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

	"github.com/versatile-sh/shinsoku/split/jest"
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
	want := []string{"node", "/p/jest.js", "--json", "--outputFile=/out/report-0.json", "--ci", "--shard=2/4", "--testSequencer=/tmp/seq.js", "--passWithNoTests"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v", argv)
	}
	for _, arg := range argv {
		if arg == "npx" || arg == "--listTests" || arg == "--runTestsByPath" {
			t.Fatalf("argv starts a second process or lists separately: %v", argv)
		}
	}
	kept, err := jest.ShardCommand([]string{"node", "/p/jest.js"}, []string{"--passWithNoTests=false"}, 1, 1, "/s.js", "/r.json")
	if err != nil || slices.Contains(kept, "--passWithNoTests") {
		t.Fatalf("user flag doubled: %v %v", kept, err)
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
	if _, _, err := jest.Assign(jest.Options{Dir: dir, Count: 2, Level: jest.LevelTest}, 1, paths); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("test level: %v", err)
	}
	if _, _, err := jest.Assign(opts, 5, paths); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("shard past count: %v", err)
	}
}
