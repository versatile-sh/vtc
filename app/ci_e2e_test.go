package app_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/report/cover"
	"github.com/versatile-sh/vtc/internal/report/junit"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

const skewProject = `version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -count=1 -covermode=set ./...
        split: {by: gotest, local: shards, target: 1m, flags: "-count=1 -covermode=set"}
`

func skewTest(pkg, body string) string {
	return "package " + pkg + "\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n" + body
}

func sleepTest(name, ms string) string {
	return "func " + name + "(t *testing.T) {\n\ttime.Sleep(" + ms + " * time.Millisecond)\n\tif F(1) != 1 {\n\t\tt.Fatal(\"F\")\n\t}\n}\n"
}

func skewSource(pkg string) string {
	return "package " + pkg + "\n\nfunc F(n int) int {\n\tif n > 0 {\n\t\treturn n\n\t}\n\treturn -n\n}\n"
}

func skewRepo(t *testing.T, project string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{"go.mod": "module example.com/skew\n\ngo 1.21\n", "vtc.yml": project}
	for _, p := range []string{"slow", "mid", "fast1", "fast2", "nofiles"} {
		all[p+"/"+p+".go"] = skewSource(p)
	}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, dir, ".vtc/\n")
	return dir
}

var skewFiles = map[string]string{
	"slow/slow_test.go":   skewTest("slow", sleepTest("TestSlow", "600")),
	"mid/mid_test.go":     skewTest("mid", sleepTest("TestMidA", "200")+sleepTest("TestMidB", "200")),
	"fast1/fast1_test.go": skewTest("fast1", sleepTest("TestFast", "40")),
	"fast2/fast2_test.go": skewTest("fast2", sleepTest("TestFast", "40")),
}

var skewTimes = map[string]int64{
	"example.com/skew/slow": 600, "example.com/skew/slow TestSlow": 600,
	"example.com/skew/mid": 400, "example.com/skew/mid TestMidA": 200, "example.com/skew/mid TestMidB": 200,
	"example.com/skew/fast1": 40, "example.com/skew/fast1 TestFast": 40,
	"example.com/skew/fast2": 40, "example.com/skew/fast2 TestFast": 40,
}

func pinSkewTimes(t *testing.T, path string) map[string]int64 {
	t.Helper()
	f, err := timing.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	measured := map[string]int64{}
	for name, unit := range f.Units {
		sleeps := skewTimes[name]
		for i := range unit.Samples {
			if measured[name] = unit.Samples[i].Milliseconds; measured[name] < sleeps {
				t.Errorf("%s sleeps %d ms and is recorded with %d", name, sleeps, measured[name])
			}
			unit.Samples[i].Milliseconds = max(sleeps, 20)
		}
	}
	for i := range f.Overhead {
		f.Overhead[i].Milliseconds = 20
	}
	f.Build, f.Machines, f.Startup = nil, nil, nil
	if err := timing.Write(path, f); err != nil {
		t.Fatal(err)
	}
	return measured
}

func ciShardDirs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = filepath.Join(".vtc", "shards", strconv.Itoa(i))
	}
	return out
}

func mustCLI(t *testing.T, env app.Env, want int, args ...string) result {
	t.Helper()
	r := cli(t, env, args...)
	if r.code != want {
		t.Fatalf("vtc %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.code, want, r.stdout, r.stderr)
	}
	return r
}

func readPlan(t *testing.T, dir string) ci.Plan {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".vtc", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ci.ParsePlan(data)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var junitTimes = regexp.MustCompile(` (time|timestamp|hostname)="[^"]*"`)

func normalJUnit(t *testing.T, data []byte) string {
	t.Helper()
	return junitTimes.ReplaceAllString(string(data), "")
}

func normalCover(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := cover.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := cover.Format(&b, p); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCIShardsRunThePlanOnceAndMatchTheUnsplitRun(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	refDir := t.TempDir()
	ref := exec.CommandContext(t.Context(), "go", "test", "-json", "-count=1", "-covermode=set", "-coverprofile="+filepath.Join(refDir, "ref.out"), "./...")
	ref.Dir = dir
	refStream, err := ref.Output()
	if err != nil {
		t.Fatalf("unsplit go test: %v", err)
	}
	refJUnit, err := junit.JUnit(junit.Stream{Reader: bytes.NewReader(refStream)})
	if err != nil {
		t.Fatal(err)
	}

	first := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	if !strings.Contains(first.stdout, "spread by the size of their test files") || !readPlan(t, dir).Even {
		t.Fatalf("a plan with no timings is not labelled even:\n%s", first.stdout)
	}
	shards := ciShardDirs(3)
	measured := map[string]int64{}
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i), "--cover")
		maps.Copy(measured, pinSkewTimes(t, filepath.Join(dir, shards[i], ci.TimesFile)))
	}
	for _, p := range []string{"slow", "mid", "fast1", "fast2"} {
		if _, ok := measured["example.com/skew/"+p]; !ok {
			t.Errorf("no shard recorded a time for %s: %v", p, measured)
		}
	}
	mustCLI(t, env, app.ExitOK, append([]string{"times", "merge"}, shards...)...)
	second := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	p := readPlan(t, dir)
	if p.Even || p.PredictedMS < 550 || !strings.Contains(second.stdout, "predicted slowest shard") {
		t.Fatalf("the timed plan does not predict the slowest shard:\n%s\nplanned with %+v\nmeasured %v", second.stdout, storedTimes(t, dir), measured)
	}
	for _, s := range p.Shards {
		if slices.Contains(s.Units, "example.com/skew/slow") && len(s.Units) != 1 {
			t.Fatalf("the 600ms package shares shard %d with %v:\n%s\nplanned with %+v\nmeasured %v", s.Index, s.Units, second.stdout, storedTimes(t, dir), measured)
		}
	}
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i), "--cover")
	}
	out := t.TempDir()
	junitPath, coverPath, summaryPath := filepath.Join(out, "junit.xml"), filepath.Join(out, "cover.out"), filepath.Join(out, "summary.md")
	ok := mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json", "--junit", junitPath, "--summary", summaryPath, "--cover", coverPath}, shards...)...)
	if !strings.Contains(ok.stdout, "PASS: every planned unit ran exactly once") {
		t.Fatalf("check output:\n%s", ok.stdout)
	}
	merged, err := os.ReadFile(junitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(merged, []byte(`name="TestSlow"`)) || !bytes.Contains(merged, []byte(`name="TestMidB"`)) {
		t.Fatalf("merged JUnit lacks the tests:\n%s", merged)
	}
	if got, want := normalJUnit(t, merged), normalJUnit(t, refJUnit); got != want {
		t.Fatalf("merged JUnit differs from the unsplit run's:\n%s\nwant:\n%s", got, want)
	}
	if got, want := normalCover(t, coverPath), normalCover(t, filepath.Join(refDir, "ref.out")); got != want {
		t.Fatalf("merged coverage differs from the unsplit run's:\n%s\nwant:\n%s", got, want)
	}
	if md, _ := os.ReadFile(summaryPath); !bytes.Contains(md, []byte("| Shard | Verdict | Estimate | Wall |")) {
		t.Fatalf("summary:\n%s", md)
	}

	t.Run("a dropped record fails", func(t *testing.T) {
		r := mustCLI(t, env, app.ExitFail, append([]string{"check", ".vtc/plan.json"}, shards[:2]...)...)
		if !strings.Contains(r.stdout, "shard 2: no record") {
			t.Fatalf("stdout:\n%s", r.stdout)
		}
	})
	t.Run("an identical record uploaded twice by a retried job counts once", func(t *testing.T) {
		again := filepath.Join(t.TempDir(), "2")
		copyRecord(t, filepath.Join(dir, shards[2]), again, func(*ci.Record) {})
		r := mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json"}, append(shards, again)...)...)
		if !strings.Contains(r.stdout, "retried  shard 2: the same record twice, counted once") {
			t.Fatalf("stdout:\n%s", r.stdout)
		}
	})
	t.Run("a retried job with another result fails", func(t *testing.T) {
		again := filepath.Join(t.TempDir(), "2")
		copyRecord(t, filepath.Join(dir, shards[2]), again, func(r *ci.Record) { r.WallMS++ })
		r := mustCLI(t, env, app.ExitFail, append([]string{"check", ".vtc/plan.json"}, append(shards, again)...)...)
		if !strings.Contains(r.stdout, "shard 2: 2 different records: a retried job uploaded another result") {
			t.Fatalf("stdout:\n%s", r.stdout)
		}
	})
	t.Run("a record from another plan fails", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "1")
		copyRecord(t, filepath.Join(dir, shards[1]), other, func(r *ci.Record) { r.Plan = "sha256:another" })
		r := mustCLI(t, env, app.ExitFail, "check", ".vtc/plan.json", shards[0], other, shards[2])
		if !strings.Contains(r.stdout, "shard 1: its record was made from another plan (sha256:another") {
			t.Fatalf("stdout:\n%s", r.stdout)
		}
	})
	for name, c := range map[string]struct {
		edit func(t *testing.T, dir string)
		want string
	}{
		"a killed shard with no record": {func(t *testing.T, d string) { t.Helper(); _ = os.Remove(filepath.Join(d, ci.RecordFile)) },
			"no record.json: the shard was killed before it finished, or its upload is incomplete"},
		"a truncated record": {func(t *testing.T, d string) { t.Helper(); truncate(t, filepath.Join(d, ci.RecordFile)) },
			"record.json is not a complete record (truncated or corrupt)"},
		"a truncated test stream": {func(t *testing.T, d string) { t.Helper(); truncate(t, filepath.Join(d, ci.StreamFile)) },
			"shard 1: test.json does not match its record (truncated or replaced)"},
	} {
		t.Run(name+" fails", func(t *testing.T) {
			partial := filepath.Join(t.TempDir(), "1")
			copyRecord(t, filepath.Join(dir, shards[1]), partial, func(*ci.Record) {})
			c.edit(t, partial)
			r := mustCLI(t, env, app.ExitFail, "check", ".vtc/plan.json", shards[0], partial, shards[2])
			if !strings.Contains(r.stdout, c.want) || !strings.Contains(r.stdout, "shard 1: no record") {
				t.Fatalf("stdout:\n%s", r.stdout)
			}
		})
	}
	for field, edit := range map[string]func(*ci.Record){
		"commit": func(r *ci.Record) { r.Identity.Commit = "0000" },
		"tree":   func(r *ci.Record) { r.Identity.Tree = "0000" },
		"flags":  func(r *ci.Record) { r.Identity.Flags += " -short" },
	} {
		t.Run("a record from another "+field+" fails", func(t *testing.T) {
			edited := filepath.Join(t.TempDir(), "1")
			copyRecord(t, filepath.Join(dir, shards[1]), edited, edit)
			r := mustCLI(t, env, app.ExitFail, "check", ".vtc/plan.json", shards[0], edited, shards[2])
			if !strings.Contains(r.stdout, "shard 1: ran on another commit, tree, toolchain or build environment, or with other flags: "+field) {
				t.Fatalf("stdout:\n%s", r.stdout)
			}
		})
	}
	t.Run("a changed tree is refused before it runs", func(t *testing.T) {
		extra := filepath.Join(dir, "fast1", "extra.go")
		if err := os.WriteFile(extra, []byte("package fast1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(extra)
		r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "0", "--out", t.TempDir())
		if !strings.Contains(r.stderr, "shard 0 refused") || !strings.Contains(r.stderr, "tree:") {
			t.Fatalf("stderr:\n%s", r.stderr)
		}
	})
	t.Run("changed flags are refused before they run", func(t *testing.T) {
		yml := filepath.Join(dir, "vtc.yml")
		changed := strings.ReplaceAll(skewProject, "-count=1 -covermode=set", "-count=1 -covermode=set -short")
		if err := os.WriteFile(yml, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.WriteFile(yml, []byte(skewProject), 0o644)
		r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "0", "--out", t.TempDir())
		if !strings.Contains(r.stderr, `flags: "-count=1 -covermode=set" in the plan, "-count=1 -covermode=set -short" here`) {
			t.Fatalf("stderr:\n%s", r.stderr)
		}
	})
}

var junitCase = regexp.MustCompile(`<testcase classname="([^"]*)" name="([^"]*)"`)

func TestCIShardWritesItsOwnJUnitAndSummaryCoveringItsPlannedTestsOnce(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	plan := readPlan(t, dir)
	out := t.TempDir()
	seen := map[string]int{}
	for i := range 2 {
		junitPath, summaryPath := filepath.Join(out, strconv.Itoa(i)+".xml"), filepath.Join(out, strconv.Itoa(i)+".md")
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i), "--junit", junitPath, "--summary", summaryPath)
		x, err := os.ReadFile(junitPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range junitCase.FindAllStringSubmatch(string(x), -1) {
			if !slices.Contains(plan.Shards[i].Units, m[1]) {
				t.Errorf("shard %d JUnit holds %s.%s, which the plan gave another shard %v", i, m[1], m[2], plan.Shards[i].Units)
			}
			seen[m[1]+"."+m[2]]++
		}
		md, err := os.ReadFile(summaryPath)
		if err != nil {
			t.Fatal(err)
		}
		head := "## vtc test: test, shard " + strconv.Itoa(i) + " of 2\n\n**PASS** in "
		if !strings.HasPrefix(string(md), head) || !bytes.Contains(md, []byte("| shard "+strconv.Itoa(i)+" |")) {
			t.Fatalf("shard %d summary:\n%s", i, md)
		}
	}
	want := []string{"example.com/skew/fast1.TestFast", "example.com/skew/fast2.TestFast", "example.com/skew/mid.TestMidA", "example.com/skew/mid.TestMidB", "example.com/skew/slow.TestSlow"}
	got := slices.Sorted(maps.Keys(seen))
	if !slices.Equal(got, want) {
		t.Fatalf("tests across the shard JUnit files %v, want %v", got, want)
	}
	for name, n := range seen {
		if n != 1 {
			t.Errorf("%s is in %d shard JUnit files", name, n)
		}
	}
}

func truncate(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyRecord(t *testing.T, from, to string, edit func(*ci.Record)) {
	t.Helper()
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ci.StreamFile, ci.RecordFile} {
		data, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatal(err)
		}
		if name == ci.RecordFile {
			var r ci.Record
			if err := json.Unmarshal(data, &r); err != nil {
				t.Fatal(err)
			}
			edit(&r)
			if data, err = r.Bytes(); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(to, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const flakyProject = `version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -count=1 ./...
        split: {by: gotest, local: shards, target: 1m, flags: "-count=1"}
`

var flakyFiles = map[string]string{
	"slow/slow_test.go": `package slow

import (
	"os"
	"testing"
)

func TestOnceThenPasses(t *testing.T) {
	mark := os.Getenv("SKEW_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o644)
		t.Fatal("first run fails")
	}
}

func TestBrokenWhenAsked(t *testing.T) {
	if os.Getenv("SKEW_BROKEN") == "1" {
		t.Fatal("broken")
	}
}
`,
}

func TestCIFlakyRerunsNeverPassAShardUnlessOptedIn(t *testing.T) {
	dir := skewRepo(t, flakyProject, flakyFiles)
	mark := filepath.Join(t.TempDir(), "mark")
	env := newEnv(t, dir, "SKEW_MARK="+mark)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")

	r := mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--flaky", "2")
	if !strings.Contains(r.stdout, "passes-alone") || !strings.Contains(r.stdout, "FAIL") {
		t.Fatalf("without --flaky-pass:\n%s", r.stdout)
	}
	mustCLI(t, env, app.ExitFail, "check", ".vtc/plan.json", ciShardDirs(1)[0])

	os.Remove(mark)
	r = mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--flaky", "2", "--flaky-pass")
	if !strings.Contains(r.stdout, "PASS by --flaky-pass") {
		t.Fatalf("with --flaky-pass:\n%s", r.stdout)
	}
	c := mustCLI(t, env, app.ExitOK, "check", ".vtc/plan.json", ciShardDirs(1)[0])
	if !strings.Contains(c.stdout, "PASS by --flaky-pass") {
		t.Fatalf("check:\n%s", c.stdout)
	}

	os.Remove(mark)
	broken := newEnv(t, dir, "SKEW_MARK="+mark, "SKEW_BROKEN=1")
	r = mustCLI(t, broken, app.ExitFail, "test", "--shard", "0", "--flaky", "2", "--flaky-pass")
	if !strings.Contains(r.stdout, "failing") {
		t.Fatalf("a test failing on every rerun:\n%s", r.stdout)
	}
	mustCLI(t, broken, app.ExitFail, "check", ".vtc/plan.json", ciShardDirs(1)[0])
}
