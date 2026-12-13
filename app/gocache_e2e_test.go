package app_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/store/fs"
)

const cacheSleepMS = 400

var cachePackages = []string{"example.com/gocache/a", "example.com/gocache/b"}

func tempDirTest(name string) string {
	return fmt.Sprintf("func %s(t *testing.T) {\n\tif err := os.WriteFile(filepath.Join(t.TempDir(), \"f\"), nil, 0o600); err != nil {\n\t\tt.Fatal(err)\n\t}\n\ttime.Sleep(%d * time.Millisecond)\n}\n", name, cacheSleepMS)
}

func goCacheRepo(t *testing.T, project string) string {
	t.Helper()
	head := "import (\n\t\"os\"\n\t\"path/filepath\"\n\t\"testing\"\n\t\"time\"\n)\n\n"
	dir := t.TempDir()
	nonce := fmt.Sprintf("package a\n\nconst Nonce = %d\n", time.Now().UnixNano())
	writeFiles(t, dir, map[string]string{
		"go.mod":       "module example.com/gocache\n\ngo 1.21\n",
		"shinsoku.yml": project,
		"a/a.go":       nonce,
		"a/a_test.go":  "package a\n\n" + head + tempDirTest("TestA1") + tempDirTest("TestA2") + tempDirTest("TestA3"),
		"b/b.go":       "package b\n",
		"b/b_test.go":  "package b\n\n" + head + tempDirTest("TestB"),
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir
}

func seedTimes(t *testing.T, dir string) {
	t.Helper()
	times := map[string]time.Duration{}
	for _, u := range []string{"example.com/gocache/a TestA1", "example.com/gocache/a TestA2", "example.com/gocache/a TestA3", "example.com/gocache/b TestB"} {
		times[u] = cacheSleepMS * time.Millisecond
	}
	if _, err := (fs.Times{Root: filepath.Join(dir, ".shinsoku", "times")}).Merge("test", "gotest", times, nil); err != nil {
		t.Fatal(err)
	}
}

var packageLine = regexp.MustCompile(`(?m)^(?:ok|FAIL)\s+(\S+)\s+(\(cached\)|\S+)`)

func packageVerdicts(text string) map[string]bool {
	out := map[string]bool{}
	for _, m := range packageLine.FindAllStringSubmatch(text, -1) {
		out[m[1]] = out[m[1]] || m[2] == "(cached)"
	}
	return out
}

func streamText(t *testing.T, data []byte) string {
	t.Helper()
	var b strings.Builder
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e struct{ Action, Test, Output string }
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Action == "output" && e.Test == "" {
			b.WriteString(e.Output)
		}
	}
	return b.String()
}

func runJSONCLI(t *testing.T, env app.Env, args ...string) runJSON {
	t.Helper()
	r := cli(t, env, args...)
	if r.code != app.ExitOK {
		t.Fatalf("shinsoku %s: exit %d\n%s%s", strings.Join(args, " "), r.code, r.stdout, r.stderr)
	}
	return runReport(t, r)
}

func runVerdicts(t *testing.T, rep runJSON) (map[string]bool, []string) {
	t.Helper()
	out := map[string]bool{}
	var commands []string
	for _, s := range rep.Steps {
		commands = append(commands, strings.Join(s.Run, "\n"))
		path, text := s.Log, ""
		if s.Results != "" {
			path = s.Results
		}
		data, err := os.ReadFile(filepath.Join(rep.Dir, path))
		if err != nil {
			t.Fatalf("step %s: %v", s.ID, err)
		}
		if text = string(data); s.Results != "" {
			text = streamText(t, data)
		}
		for pkg, cached := range packageVerdicts(text) {
			out[pkg] = out[pkg] || cached
		}
	}
	return out, commands
}

func assertReplayed(t *testing.T, label string, first, second map[string]bool) {
	t.Helper()
	for _, pkg := range cachePackages {
		if _, ok := first[pkg]; !ok {
			t.Fatalf("%s: run 1 never tested %s: %v", label, pkg, first)
		}
		if first[pkg] {
			t.Fatalf("%s: run 1 replayed %s from a cache that must be cold: %v", label, pkg, first)
		}
		if !second[pkg] {
			t.Fatalf("%s: with nothing changed, run 2 ran %s again instead of replaying it from go's test cache: %v", label, pkg, second)
		}
	}
}

func goCacheEnv(t *testing.T, dir string) app.Env {
	t.Helper()
	needGo(t)
	return newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GODEBUG=")
}

func TestAnUnchangedGoTestStepReplaysFromGosTestCache(t *testing.T) {
	dir := goCacheRepo(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n")
	env := goCacheEnv(t, dir)
	rep1 := runJSONCLI(t, env, "run", "--json")
	rep2 := runJSONCLI(t, env, "run", "--json")
	first, _ := runVerdicts(t, rep1)
	second, _ := runVerdicts(t, rep2)
	assertReplayed(t, "unsplit", first, second)
}

func TestAnUnchangedSplitGoTestStepReplaysEveryShardFromGosTestCache(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, shards: 2, tests: true, overhead: 1ms}\n"
	dir := goCacheRepo(t, yml)
	seedTimes(t, dir)
	env := goCacheEnv(t, dir)
	rep1 := runJSONCLI(t, env, "run", "--json")
	rep2 := runJSONCLI(t, env, "run", "--json")
	first, plan1 := runVerdicts(t, rep1)
	second, plan2 := runVerdicts(t, rep2)
	if !slices.ContainsFunc(plan1, func(c string) bool { return strings.Contains(c, "-run '") }) {
		t.Fatalf("the plan cuts no package, so no shard carries a quoted -run pattern: %q", plan1)
	}
	if !slices.Equal(plan1, plan2) {
		t.Fatalf("with nothing changed the shards differ:\n%q\n%q", plan1, plan2)
	}
	assertReplayed(t, "split", first, second)
}

func TestASplitStepKeepsItsShardsWhenTimesMoveWithinNoise(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, shards: 2, tests: true, overhead: 1ms}\n"
	dir := goCacheRepo(t, yml)
	seedTimes(t, dir)
	env := goCacheEnv(t, dir)
	_, plan1 := runVerdicts(t, runJSONCLI(t, env, "run", "--json"))
	data, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "times", "test.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Layout [][]string `json:"layout"`
	}
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	pair := slices.IndexFunc(recorded.Layout, func(units []string) bool {
		return len(units) == 2 && strings.HasPrefix(units[0], cachePackages[0]+" ") && strings.HasPrefix(units[1], cachePackages[0]+" ")
	})
	if len(recorded.Layout) != 2 || pair < 0 {
		t.Fatalf("recorded layout %q, want two shards, one holding two tests of %s", recorded.Layout, cachePackages[0])
	}
	moved := map[string]time.Duration{}
	for _, u := range []string{"example.com/gocache/a TestA1", "example.com/gocache/a TestA2", "example.com/gocache/a TestA3", "example.com/gocache/b TestB"} {
		moved[u] = cacheSleepMS * time.Millisecond
	}
	for _, u := range recorded.Layout[pair] {
		moved[u] = (cacheSleepMS + 20) * time.Millisecond
	}
	moved[cachePackages[0]] = moved["example.com/gocache/a TestA1"] + moved["example.com/gocache/a TestA2"] + moved["example.com/gocache/a TestA3"]
	moved[cachePackages[1]] = moved["example.com/gocache/b TestB"]
	if _, err := (fs.Times{Root: filepath.Join(dir, ".shinsoku", "times")}).Merge("test", "gotest", moved, nil); err != nil {
		t.Fatal(err)
	}
	_, plan2 := runVerdicts(t, runJSONCLI(t, env, "run", "--json"))
	if !slices.Equal(plan1, plan2) {
		t.Fatalf("times moved by 20ms of %dms re-cut the shards:\n%q\n%q", cacheSleepMS, plan1, plan2)
	}
}

func TestACIShardRunTwiceReplaysFromGosTestCache(t *testing.T) {
	dir := goCacheRepo(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, target: 1m}\n")
	env := goCacheEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	shard := func() map[string]bool {
		mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
		data, err := os.ReadFile(filepath.Join(dir, ciShardDirs(1)[0], ci.StreamFile))
		if err != nil {
			t.Fatal(err)
		}
		return packageVerdicts(streamText(t, data))
	}
	first := shard()
	second := shard()
	assertReplayed(t, "ci shard", first, second)
}
