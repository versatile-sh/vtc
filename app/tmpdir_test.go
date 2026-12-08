package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const goTestGateYML = `version: 1
gates:
  check:
    steps:
      - id: test
        run: go test -count=1 ./...
        split: {by: gotest, local: shards, target: 2m, flags: "-count=1"}
`

const tmpRecorderTest = `package rec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecord(t *testing.T) {
	tmp := os.Getenv("TMPDIR")
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "go-build") {
			left = append(left, e.Name())
		}
	}
	f, err := os.OpenFile(os.Getenv("RECORD"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(tmp + " " + strings.Join(left, ",") + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "left"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FAIL") != "" {
		t.Fatal("asked to fail")
	}
}
`

func needGo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
}

func tmpModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module example.com/tmp\n\ngo 1.21\n"
	writeFiles(t, dir, files)
	return dir
}

func withEnv(env app.Env, extra ...string) app.Env {
	env.Environ = append(append([]string(nil), env.Environ...), extra...)
	env.Registry = app.DefaultRegistry(env.Environ)
	return env
}

func TestAGoTestStepGetsTheSameEmptyTMPDIRInEveryRun(t *testing.T) {
	needGo(t)
	dir := tmpModule(t, map[string]string{"shinsoku.yml": goTestGateYML, "rec/rec.go": "package rec\n", "rec/rec_test.go": tmpRecorderTest})
	record := filepath.Join(t.TempDir(), "record.txt")
	env := withEnv(newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off"), "RECORD="+record)
	if r := cli(t, env, "run"); r.code != 0 {
		t.Fatalf("first run: %s%s", r.stdout, r.stderr)
	}
	if r := cli(t, withEnv(env, "FAIL=1"), "run", "--keep-tmp"); r.code == 0 {
		t.Fatalf("second run must fail: %s%s", r.stdout, r.stderr)
	}
	data, _ := os.ReadFile(record)
	kept := strings.Fields(strings.Split(string(data), "\n")[1])[0]
	if _, err := os.Stat(filepath.Join(kept, "left")); err != nil {
		t.Fatalf("--keep-tmp must keep the failed step's TMPDIR: %v", err)
	}
	if r := cli(t, env, "run"); r.code != 0 {
		t.Fatalf("third run: %s%s", r.stdout, r.stderr)
	}
	data, _ = os.ReadFile(record)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 {
		t.Fatalf("records %q, want 3", lines)
	}
	for _, l := range lines {
		if strings.TrimSpace(l) != strings.TrimSpace(lines[0]) || strings.Contains(l, "left") {
			t.Fatalf("TMPDIR and leftovers per run %q, want one path, empty at every start", lines)
		}
	}
	if !strings.HasPrefix(lines[0], env.Temp) || strings.HasPrefix(lines[0], dir) {
		t.Fatalf("TMPDIR %q must live under the system temp %s, outside the project", lines[0], env.Temp)
	}
}

func TestAStepThatWritesIntoTMPDIRBeforeGoTestNeverReplaysAStalePass(t *testing.T) {
	needGo(t)
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: t\n        run: ['echo \"$V\" > \"$TMPDIR/cfg\"', 'go test ./b']\n"
	test := "package b\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n\t\"testing\"\n)\n\nfunc TestCfg(t *testing.T) {\n\tdata, err := os.ReadFile(filepath.Join(os.Getenv(\"TMPDIR\"), \"cfg\"))\n\tif err != nil || string(data) != \"good\\n\" {\n\t\tt.Fatalf(\"cfg %q %v\", data, err)\n\t}\n}\n"
	dir := tmpModule(t, map[string]string{"shinsoku.yml": yml, "b/b.go": "package b\n", "b/b_test.go": test})
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	if r := cli(t, withEnv(env, "V=good"), "run"); r.code != 0 {
		t.Fatalf("good run: %s%s", r.stdout, r.stderr)
	}
	if r := cli(t, withEnv(env, "V=bad"), "run"); r.code == 0 {
		t.Fatalf("a step that prepares $TMPDIR itself must get a fresh one and fail on the bad input: %s%s", r.stdout, r.stderr)
	}
}

func TestAReadOnlyFolderLeftInTMPDIRBreaksNoLaterRun(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: t\n        run: 'mkdir \"$TMPDIR/rod\" && echo z > \"$TMPDIR/rod/f\" && chmod 555 \"$TMPDIR/rod\" && echo \"$TMPDIR\" >> \"$PWD/tmpdirs.txt\"'\n"
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"shinsoku.yml": yml})
	env := newEnv(t, dir)
	for i := range 3 {
		if r := cli(t, env, "run"); r.code != 0 {
			t.Fatalf("run %d: %s%s", i+1, r.stdout, r.stderr)
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "tmpdirs.txt"))
	for _, p := range strings.Fields(string(data)) {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("TMPDIR %s with a read-only folder must be removed when its step ends: %v", p, err)
		}
	}
}
