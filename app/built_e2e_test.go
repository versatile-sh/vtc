//go:build unix

package app_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const builtProject = `version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -count=1 ./...
        split: {by: gotest, shards: 2, flags: "-count=1"}
`

const whereTest = "package fast1\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestWhere(t *testing.T) { t.Log(\"binary \" + os.Args[0]) }\n"

func builtRepo(t *testing.T) string {
	t.Helper()
	files := maps.Clone(skewFiles)
	files["fast1/where_test.go"] = whereTest
	return skewRepo(t, builtProject, files)
}

func shardStreams(t *testing.T, dir string, n int) string {
	t.Helper()
	var all strings.Builder
	for i := range n {
		data, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "shards", strconv.Itoa(i), "test.json"))
		if err != nil {
			t.Fatal(err)
		}
		all.Write(data)
	}
	return all.String()
}

func asIs(_ *testing.T, dir string) string {
	return dir
}

func throughSymlink(t *testing.T, dir string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "repo")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func TestCIShardsRunTheBinariesThePlanBuiltOnce(t *testing.T) {
	runBuiltShards(t, asIs)
}

func TestCIShardsRunThePlanBinariesOfARepositoryReachedThroughASymlink(t *testing.T) {
	runBuiltShards(t, throughSymlink)
}

func runBuiltShards(t *testing.T, place func(*testing.T, string) string) {
	t.Helper()
	dir := place(t, builtRepo(t))
	env := newEnv(t, dir)
	plan := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--build")
	if !strings.Contains(plan.stdout, "built    4 packages with a test binary, 1 package without test files, 0 packages left to go test") {
		t.Fatalf("plan --build:\n%s", plan.stdout)
	}
	for i := range 2 {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	r := mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(2)...)...)
	if !strings.Contains(r.stdout, "PASS: every planned unit ran exactly once") {
		t.Fatalf("check:\n%s", r.stdout)
	}
	if stream := shardStreams(t, dir, 2); !strings.Contains(stream, filepath.Join(".shinsoku", "build")) {
		t.Fatalf("TestWhere did not run from a binary of .shinsoku/build:\n%s", stream)
	}
}

func TestCIPlanBuildsOnceWhenTheStepAsksForBinariesBuild(t *testing.T) {
	files := maps.Clone(skewFiles)
	files["fast1/where_test.go"] = whereTest
	project := strings.Replace(builtProject, `flags: "-count=1"}`, `flags: "-count=1", binaries: build}`, 1)
	dir := skewRepo(t, project, files)
	env := newEnv(t, dir)
	plan := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	if !strings.Contains(plan.stdout, "built    4 packages with a test binary") {
		t.Fatalf("plan without --build:\n%s", plan.stdout)
	}
	for i := range 2 {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	if stream := shardStreams(t, dir, 2); !strings.Contains(stream, filepath.Join(".shinsoku", "build")) {
		t.Fatalf("TestWhere did not run from a binary of .shinsoku/build:\n%s", stream)
	}
}

func TestCIPlanBuildsNothingWithoutBinariesBuild(t *testing.T) {
	for _, option := range []string{"", ", binaries: reuse", ", binaries: link"} {
		files := maps.Clone(skewFiles)
		files["fast1/where_test.go"] = whereTest
		project := strings.Replace(builtProject, `flags: "-count=1"}`, `flags: "-count=1"`+option+"}", 1)
		dir := skewRepo(t, project, files)
		plan := mustCLI(t, newEnv(t, dir), app.ExitOK, "plan", "test", "--shards", "2")
		if strings.Contains(plan.stdout, "built ") {
			t.Fatalf("binaries %q built at plan time:\n%s", option, plan.stdout)
		}
		if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "build")); !os.IsNotExist(err) {
			t.Fatalf("binaries %q left a build directory (%v)", option, err)
		}
	}
}

func TestCIShardsCompileWhenTheBuildIsForAnotherPlan(t *testing.T) {
	dir := builtRepo(t)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--build")
	manifest := filepath.Join(dir, ".shinsoku", "build", "manifest.json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m["plan"] = "sha256:other"
	edited, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		r := mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
		if !strings.Contains(r.stderr, "ignored: built for another plan") {
			t.Fatalf("shard %d did not say why it ignored the build:\n%s", i, r.stderr)
		}
	}
	mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(2)...)...)
	if stream := shardStreams(t, dir, 2); strings.Contains(stream, filepath.Join(".shinsoku", "build")) {
		t.Fatalf("a shard ran a binary built for another plan:\n%s", stream)
	}
}
