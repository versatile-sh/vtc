package app_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/ciresults"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

const resultsFlag = ".vtc/results.bin"

func resultsRepo(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the vxtest engine does not run on Windows")
	}
	dir := t.TempDir()
	files := map[string]string{"go.mod": "module example.com/res\n\ngo 1.21\n",
		"vtc.yml":          "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, target: 1m}\n",
		"p1/testdata/in":   "in\n",
		"p1/input_test.go": "package p1\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestInput(t *testing.T) {\n\tif _, err := os.Getwd(); err != nil {\n\t\tt.Fatal(err)\n\t}\n\tif b, err := os.ReadFile(\"testdata/in\"); err != nil || string(b) != \"in\\n\" || os.Getenv(\"RES_BREAK\") == \"p1\" {\n\t\tt.Fatal(string(b), err)\n\t}\n}\n",
	}
	for i := 1; i <= 4; i++ {
		p := fmt.Sprintf("p%d", i)
		files[p+"/p.go"] = "package " + p + "\n\nfunc F() int { return " + strconv.Itoa(i) + " }\n"
		files[p+"/p_test.go"] = "package " + p + "\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {\n\tif F() != " + strconv.Itoa(i) + " {\n\t\tt.Fatal(F())\n\t}\n}\n"
	}
	writeTree(t, dir, files)
	commitAll(t, dir, ".vtc/\n")
	return dir
}

type ciRun struct {
	t       *testing.T
	src     string
	runner  string
	results []byte
	extra   []string
}

func (c *ciRun) machine() (string, app.Env) {
	c.t.Helper()
	if c.runner == "" {
		c.runner = c.t.TempDir()
	}
	dir := filepath.Join(c.runner, "tree")
	if err := os.RemoveAll(dir); err != nil {
		c.t.Fatal(err)
	}
	git(c.t, c.runner, "clone", "-q", c.src, "tree")
	env := newEnv(c.t, dir, append([]string{"VTC_VXTEST=", "CI=true", "XDG_CACHE_HOME=" + c.t.TempDir()}, c.extra...)...)
	if c.results != nil {
		writeTree(c.t, dir, map[string]string{resultsFlag: string(c.results)})
	}
	return dir, env
}

type shardRun struct {
	result
	dir string
}

func (c *ciRun) run(shards int, want map[int]int, spoil func(i int, dir string), kept func(env app.Env, dir string) result) []shardRun {
	c.t.Helper()
	dir, env := c.machine()
	mustCLI(c.t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(shards))
	plan, err := os.ReadFile(filepath.Join(dir, ".vtc", "plan.json"))
	if err != nil {
		c.t.Fatal(err)
	}
	uploaded := c.t.TempDir()
	var out []shardRun
	for i := range shards {
		dir, env := c.machine()
		writeTree(c.t, dir, map[string]string{".vtc/plan.json": string(plan)})
		r := mustCLI(c.t, env, want[i], "test", "--shard", strconv.Itoa(i), "--results", resultsFlag)
		record := filepath.Join(dir, ciShardDirs(shards)[i])
		if spoil != nil {
			spoil(i, record)
		}
		copied := filepath.Join(uploaded, ciShardDirs(shards)[i])
		if err := os.CopyFS(copied, os.DirFS(record)); err != nil {
			c.t.Fatal(err)
		}
		out = append(out, shardRun{r, copied})
	}
	dir, env = c.machine()
	writeTree(c.t, dir, map[string]string{".vtc/plan.json": string(plan)})
	if err := os.CopyFS(dir, os.DirFS(uploaded)); err != nil {
		c.t.Fatal(err)
	}
	kept(env, dir)
	c.results, err = os.ReadFile(filepath.Join(dir, resultsFlag))
	if err != nil && !os.IsNotExist(err) {
		c.t.Fatal(err)
	}
	return out
}

func (c *ciRun) check(want, shards int, more ...string) func(app.Env, string) result {
	return func(env app.Env, _ string) result {
		args := append([]string{"check", ".vtc/plan.json"}, ciShardDirs(shards)...)
		env.Environ = append(env.Environ, more...)
		return mustCLI(c.t, env, want, append(args, "--results", resultsFlag)...)
	}
}

func ranIn(t *testing.T, runs []shardRun) (ran []string) {
	t.Helper()
	for _, r := range runs {
		stream, err := os.ReadFile(filepath.Join(r.dir, ci.StreamFile))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"p1", "p2", "p3", "p4"} {
			name := "example.com/res/" + p
			if bytes.Contains(stream, []byte(`"Package":"`+name+`"`)) && !bytes.Contains(stream, []byte(name+"\\t(cached)")) {
				ran = append(ran, p)
			}
		}
	}
	return ran
}

func TestTheResultsOfEveryShardReplayOnEveryMachineOfTheNextRun(t *testing.T) {
	c := &ciRun{t: t, src: resultsRepo(t)}
	if ran := ranIn(t, c.run(2, nil, nil, c.check(app.ExitOK, 2))); len(ran) != 4 {
		t.Fatalf("the first run ran %v, want all four", ran)
	}
	first := c.results
	if ran := ranIn(t, c.run(3, nil, nil, c.check(app.ExitOK, 3))); len(ran) != 0 {
		t.Fatalf("nothing changed and the packages moved to other machines, yet %v ran", ran)
	}
	if !bytes.Equal(first, c.results) {
		t.Fatal("a run that replayed everything rewrote the results file")
	}
	writeTree(t, c.src, map[string]string{"p1/testdata/in": "changed\n"})
	git(t, c.src, "commit", "-qam", "break p1")
	runs := c.run(1, map[int]int{0: app.ExitFail}, nil, c.check(app.ExitFail, 1))
	if ran := ranIn(t, runs); strings.Join(ran, " ") != "p1" {
		t.Fatalf("after a change of a file p1 reads %v ran, want p1 alone", ran)
	}
	if !bytes.Equal(first, c.results) {
		t.Fatal("a failed shard changed the results file")
	}
}

func TestOnlyPassedAndWholeShardsGiveResultsToTheNextRun(t *testing.T) {
	for name, tc := range map[string]struct {
		want  map[int]int
		env   []string
		spoil func(t *testing.T, dir string)
	}{
		"a failed shard": {want: map[int]int{0: app.ExitFail}, env: []string{"RES_BREAK=p1"}},
		"a killed shard": {spoil: func(t *testing.T, dir string) {
			t.Helper()
			remove(t, filepath.Join(dir, ci.RecordFile))
		}},
		"a file cut short": {spoil: func(t *testing.T, dir string) {
			t.Helper()
			truncate(t, filepath.Join(dir, ci.ResultsFile))
		}},
		"a file of another shard": {spoil: func(t *testing.T, dir string) {
			t.Helper()
			writeTree(t, dir, map[string]string{ci.ResultsFile: "other"})
		}},
		"a record of a different plan": {spoil: func(t *testing.T, dir string) {
			t.Helper()
			replaceIn(t, filepath.Join(dir, ci.RecordFile), `"plan": "sha256:`, `"plan": "sha256:0`)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := &ciRun{t: t, src: resultsRepo(t), extra: tc.env}
			var gave string
			runs := c.run(1, tc.want, func(_ int, dir string) {
				if tc.spoil != nil {
					tc.spoil(t, dir)
				}
			}, func(env app.Env, dir string) result {
				r := cli(t, env, "check", ".vtc/plan.json", ciShardDirs(1)[0], "--results", resultsFlag)
				gave = r.stdout
				return r
			})
			if c.results != nil {
				t.Fatalf("the shard gave results to the next run:\n%s\n%s", runs[0].stdout, gave)
			}
		})
	}
}

func TestADamagedResultsFileMakesTheTestsRun(t *testing.T) {
	c := &ciRun{t: t, src: resultsRepo(t)}
	c.run(1, nil, nil, c.check(app.ExitOK, 1))
	good := c.results
	for name, bad := range map[string][]byte{"cut short": good[:len(good)/3], "empty": {}, "not a results file": []byte("cached\n")} {
		c.results = bad
		runs := c.run(1, nil, nil, c.check(app.ExitOK, 1))
		if ran := ranIn(t, runs); len(ran) != 4 || !strings.Contains(runs[0].stderr, "damaged") {
			t.Fatalf("%s: %v ran, want all four and a warning:\n%s", name, ran, runs[0].stderr)
		}
		if len(c.results) < len(good)/2 {
			t.Fatalf("%s: the damaged file was not replaced", name)
		}
	}
}

func TestResultsOfAnotherEngineAreNotReplayed(t *testing.T) {
	c := &ciRun{t: t, src: resultsRepo(t)}
	c.run(1, nil, nil, c.check(app.ExitOK, 1))
	f, err := ciresults.Open(writeResults(t, c.results))
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "results.bin")
	old := *f
	old.Engine = "an older engine"
	if _, err := ciresults.Join(other, nil, []*ciresults.File{&old}, nil, time.Now(), ciresults.DefaultLimits); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if c.results, err = os.ReadFile(other); err != nil {
		t.Fatal(err)
	}
	runs := c.run(1, nil, nil, c.check(app.ExitOK, 1))
	if ran := ranIn(t, runs); len(ran) != 4 || !strings.Contains(runs[0].stdout, "of another engine (an older engine)") {
		t.Fatalf("%v ran, want all four and a word on why:\n%s", ran, runs[0].stdout)
	}
	if bytes.Contains(c.results, []byte("an older engine")) {
		t.Fatal("the joined file still holds the results of the older engine")
	}
}

func writeResults(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "results.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestARunInTheDefaultBranchsScopeForAPullRequestWritesNoResults(t *testing.T) {
	c := &ciRun{t: t, src: resultsRepo(t)}
	for _, event := range []string{"pull_request_target", "workflow_run"} {
		c.run(1, nil, nil, c.check(app.ExitOK, 1, "GITHUB_EVENT_NAME="+event))
		if c.results != nil {
			t.Fatalf("%s: results were written for the runs of the default branch", event)
		}
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func replaceIn(t *testing.T, path, old, next string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(data, []byte(old)) {
		t.Fatalf("%s does not hold %q (%v)", path, old, err)
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte(old), []byte(next), 1), 0o600); err != nil {
		t.Fatal(err)
	}
}
