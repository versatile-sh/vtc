package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const replayEnvProbe = `package envp

import (
	"os"
	"testing"
)

func TestEnv(t *testing.T) {
	if os.Getenv("REPLAY_PROBE") != "a" {
		t.Fatal("env changed")
	}
}
`

const replayFileProbe = `package filep

import (
	"os"
	"testing"
)

func TestFile(t *testing.T) {
	b, _ := os.ReadFile("../data/x.txt")
	if string(b) != "a" {
		t.Fatal("file changed")
	}
}
`

const replayDirProbe = `package dirp

import (
	"os"
	"testing"
)

func TestDir(t *testing.T) {
	if _, err := os.Stat("../data/y.txt"); err == nil {
		t.Fatal("y.txt exists")
	}
}
`

const replayProject = "version: 1\ngates:\n  plain:\n    steps:\n      - id: test\n        run: go test -timeout=0 ./...\n  split:\n    steps:\n      - id: test\n        run: go test -timeout=0 ./...\n        split: {by: gotest, shards: 2, flags: \"-timeout=0\"}\n"

func TestAStepWithoutCountOneReplaysOnlyWhatGoTestWouldReplay(t *testing.T) {
	for _, gate := range []string{"plain", "split"} {
		t.Run(gate, func(t *testing.T) {
			dir, _ := goModule(t, map[string]string{
				"envp/e_test.go": replayEnvProbe, "filep/f_test.go": replayFileProbe, "dirp/d_test.go": replayDirProbe,
				"data/x.txt": "a", "shinsoku.yml": replayProject,
			})
			commitAll(t, dir, ".shinsoku/\n")
			cache := t.TempDir()
			run := func(probe string) int {
				env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GOCACHE="+cache, "REPLAY_PROBE="+probe)
				return cli(t, env, "run", "--gate", gate).code
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			steps := []struct {
				name  string
				apply func() int
				want  int
			}{
				{"first run", func() int { return run("a") }, app.ExitOK},
				{"replay of an unchanged tree", func() int { return run("a") }, app.ExitOK},
				{"an environment variable the test read changed", func() int { return run("b") }, app.ExitFail},
				{"the variable back", func() int { return run("a") }, app.ExitOK},
				{"a file the test read changed", func() int { write("data/x.txt", "b"); return run("a") }, app.ExitFail},
				{"the file back", func() int { write("data/x.txt", "a"); return run("a") }, app.ExitOK},
				{"a file the test looked for appeared", func() int { write("data/y.txt", ""); return run("a") }, app.ExitFail},
				{"the file gone", func() int { _ = os.Remove(filepath.Join(dir, "data", "y.txt")); return run("a") }, app.ExitOK},
			}
			for _, s := range steps {
				if got := s.apply(); got != s.want {
					t.Fatalf("%s: exit %d, want %d (go test's cache reruns this test, so vtc must not replay a pass)", s.name, got, s.want)
				}
			}
		})
	}
}
