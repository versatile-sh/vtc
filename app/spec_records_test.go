package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const layoutYML = `version: 1
gates:
  check:
    steps:
      - id: api
        run: sh tool.sh .vtc a.spec b.spec
        split:
          by: spec
          shards: 2
          files: ["*.spec"]
          command: sh tool.sh {results} {specs}
`

const layoutTool = `body=
[ "$2" = "$FAILS" ] && body='<failure message="down"/>'
printf '<testsuite file="%s"><testcase name="t" time="0.01">%s</testcase></testsuite>\n' "$2" "$body" > "$1/junit.xml"
[ -z "$body" ]
`

func TestTheCheckTakesTheFolderThatHoldsTheRecords(t *testing.T) {
	dir, all := t.TempDir(), filepath.Join(".vtc", "all")
	put := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{"vtc.yml": layoutYML, "tool.sh": layoutTool, "a.spec": "a\n", "b.spec": "b\n"} {
		put(name, text)
	}
	commitAll(t, dir, ".vtc/\n")
	env := newEnv(t, dir, "FAILS=")
	leave := func(want int, as, shard, attempt, fails string) {
		t.Helper()
		mustCLI(t, withEnv(env, "GITHUB_RUN_ATTEMPT="+attempt, "FAILS="+fails), want, "spec", "test", "--shard", shard, "--out", ".vtc/left/"+as)
	}
	mustCLI(t, env, app.ExitOK, "spec", "plan", "api", "--shards", "2")
	leave(app.ExitOK, "other", "1", "1", "")
	mustCLI(t, env, app.ExitOK, "spec", "plan", "api", "--shards", "2")
	leave(app.ExitFail, "0-1", "0", "1", "a.spec")
	leave(app.ExitOK, "1-1", "1", "1", "")
	leave(app.ExitOK, "0-2", "0", "2", "")
	put(".vtc/left/died/progress.ndjson", "")
	put(".vtc/left/pictures/a.png", "")
	put(".vtc/left/0-1/results-files/downloads/log.txt", "a file that a test downloaded")

	const whole, replaced = "ok       every one of the 2 specs ran exactly once\n", "earlier  1 folder of an earlier attempt does not count, because a later one replaced it: "
	itself := filepath.Join(all, "record.json")
	for name, c := range map[string]struct {
		folders map[string]string
		code    int
		check   []string
		times   string
	}{
		"a folder for each shard":                               {folders: map[string]string{"0": "0-1", "1": "1-1"}, code: app.ExitFail, check: []string{whole, "a.spec › t: down"}, times: "2 specs merged"},
		"a folder for each job, with its shards in it":          {folders: map[string]string{"job-1/0": "0-2", "job-2/1": "1-1"}, check: []string{whole}, times: "2 specs merged"},
		"the only record, in the folder itself":                 {folders: map[string]string{"": "0-1"}, code: app.ExitFail, check: []string{"shard 1 has no record", "a.spec › t: down"}, times: "1 spec merged"},
		"two attempts at a shard":                               {folders: map[string]string{"0-1": "0-1", "0-2": "0-2", "1": "1-1"}, check: []string{whole, replaced + filepath.Join(all, "0-1") + "\n"}, times: "2 specs merged"},
		"the only record of the first attempt beside the later": {folders: map[string]string{"": "0-1", "0": "0-2", "1": "1-1"}, check: []string{whole, replaced + itself + "\n"}, times: "2 specs merged"},
		"a record of another plan beside those of this one":     {folders: map[string]string{"": "other", "0": "0-1", "1": "1-1"}, code: app.ExitFail, check: []string{itself + " ran another plan"}, times: "2 specs merged"},
		"one record twice":                                      {folders: map[string]string{"": "1-1", "0": "0-2", "1": "1-1"}, code: app.ExitFail, check: []string{filepath.Join(all, "1") + " is a second record of shard 1"}, times: "2 specs merged"},
		"a shard that died, beside a folder of something else":  {folders: map[string]string{"0": "0-2", "1": "died", "pictures": "pictures"}, code: app.ExitFail, check: []string{filepath.Join(all, "1") + " holds no readable record", "read the log of its job"}, times: filepath.Join(all, "1") + " holds no times.json"},
		"no record at all":                                      {folders: map[string]string{"pictures": "pictures"}, code: app.ExitFail, check: []string{all + " holds no readable record"}, times: "no folder holds a times.json"},
	} {
		if err := os.RemoveAll(filepath.Join(dir, all)); err != nil {
			t.Fatal(err)
		}
		for as, from := range c.folders {
			if err := os.CopyFS(filepath.Join(dir, all, as), os.DirFS(filepath.Join(dir, ".vtc", "left", from))); err != nil {
				t.Fatal(err)
			}
		}
		check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", all)
		for _, says := range c.check {
			if check.code != c.code || !strings.Contains(check.stdout, says) || strings.Contains(check.stdout, "pictures") {
				t.Errorf("%s: want exit %d and %q, got %d\n%s%s", name, c.code, says, check.code, check.stdout, check.stderr)
			}
		}
		if times := cli(t, env, "spec", "times", "merge", all, "--out", ".vtc/times.json"); !strings.Contains(times.stdout+times.stderr, c.times) {
			t.Errorf("%s: want the times to say %q, got %d\n%s%s", name, c.times, times.code, times.stdout, times.stderr)
		}
	}

	r := cli(t, env, "spec", "check", ".vtc/spec-plan.json", all+"/shard-*")
	if want := "(fix: give the folder " + all + " and not a pattern"; r.code != app.ExitFail || !strings.Contains(r.stdout, want) {
		t.Errorf("a pattern that matches nothing: want exit 1 and %q, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
	}
}
