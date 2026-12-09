//go:build linux || darwin

package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

func TestATrustedUnchangedRunStartsNoGoTest(t *testing.T) {
	r := newTrustedRepo(t)
	out, starts := r.rerun(t)
	if !strings.Contains(out, "NOTHING AFFECTED") {
		t.Fatalf("a trusted run of an unchanged tree whose go test cache replays every package must skip the step: %q\n%s", starts, out)
	}
	for _, s := range starts {
		if strings.HasPrefix(s, "test ") || strings.HasPrefix(s, "list ") || strings.HasPrefix(s, "version") {
			t.Fatalf("a trusted unchanged run started go %q: %q", s, starts)
		}
	}
	if len(starts) > 2 {
		t.Fatalf("a trusted unchanged run started go %d times, want at most 2 (GOFLAGS check and one env -json): %q", len(starts), starts)
	}
}

func TestATrustedUnchangedRunOfARepositoryReachedThroughASymlinkStartsNoGoTest(t *testing.T) {
	r := trustedRepoAt(t, throughSymlink)
	if out, starts := r.rerun(t); !strings.Contains(out, "NOTHING AFFECTED") {
		t.Fatalf("a trusted unchanged run through a symlinked path must skip the step as through the real path: %q\n%s", starts, out)
	}
}

type replayFixture struct {
	trustedRepo
	outside string
}

func newReplayFixture(t *testing.T, extra ...string) replayFixture {
	t.Helper()
	log := spawnLog(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFiles(t, filepath.Dir(outside), map[string]string{filepath.Base(outside): "a\n"})
	test := "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestReads(t *testing.T) {\n\t_ = os.Getenv(\"REPLAY_VAR\")\n" +
		"\tif _, err := os.ReadFile(\"testdata/in.txt\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n\t_, _ = os.ReadFile(" + strconv.Quote(outside) + ")\n}\n"
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/replay\n\ngo 1.21\n", "shinsoku.yml": trustedProject,
		"a/a.go": "package a\n\nconst Nonce = " + strconv.FormatInt(time.Now().UnixNano(), 10) + "\n", "a/a_test.go": test, "a/testdata/in.txt": "one\n",
		"b/b.go": "package b\n", "b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
	})
	commitAll(t, dir, ".shinsoku/\n")
	age(t, filepath.Join(dir, "a", "testdata", "in.txt"), time.Hour)
	env := goCacheEnv(t, dir)
	env.Environ = append(env.Environ, append([]string{"REPLAY_VAR=a"}, extra...)...)
	env.Registry = app.DefaultRegistry(env.Environ)
	f := replayFixture{trustedRepo: trustedRepo{dir: dir, env: env, log: log}, outside: outside}
	if got := cli(t, env, "run"); got.code != app.ExitOK {
		t.Fatalf("first run: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	writeFiles(t, dir, map[string]string{"a/extra.go": "package a\n\nconst Extra = 1\n"})
	if got := cli(t, env, "shadow"); got.code != app.ExitOK {
		t.Fatalf("shadow: %d\n%s%s", got.code, got.stdout, got.stderr)
	}
	if err := os.Remove(filepath.Join(dir, "a", "extra.go")); err != nil {
		t.Fatal(err)
	}
	cli(t, env, "run")
	return f
}

func age(t *testing.T, path string, by time.Duration) {
	t.Helper()
	old := time.Now().Add(-by)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func (f *replayFixture) setEnv(kv string) {
	f.env.Environ = append(slices.Clone(f.env.Environ), kv)
	f.env.Registry = app.DefaultRegistry(f.env.Environ)
}

func (f *replayFixture) startsGoTest(t *testing.T) (bool, int, string) {
	t.Helper()
	if err := os.Remove(f.log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	got := cli(t, f.env, "run")
	return slicesHasPrefix(f.goStarts(t), "test "), got.code, got.stdout + got.stderr
}

func TestTheTrustedSkipRunsGoTestExactlyWhenGoTestsCacheWouldMiss(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(t *testing.T, f *replayFixture)
		goMisses bool
	}{
		{name: "nothing changed", mutate: func(*testing.T, *replayFixture) {}},
		{name: "a variable a test reads changed", goMisses: true, mutate: func(_ *testing.T, f *replayFixture) { f.setEnv("REPLAY_VAR=b") }},
		{name: "a variable a test reads was unset", goMisses: true, mutate: func(_ *testing.T, f *replayFixture) {
			f.env.Environ = slices.DeleteFunc(slices.Clone(f.env.Environ), func(kv string) bool { return strings.HasPrefix(kv, "REPLAY_VAR=") })
			f.env.Registry = app.DefaultRegistry(f.env.Environ)
		}},
		{name: "a file a test reads was touched, its content the same", goMisses: true, mutate: func(t *testing.T, f *replayFixture) {
			t.Helper()
			age(t, filepath.Join(f.dir, "a", "testdata", "in.txt"), 30*time.Minute)
		}},
		{name: "a file a test reads was deleted", goMisses: true, mutate: func(t *testing.T, f *replayFixture) {
			t.Helper()
			if err := os.Remove(filepath.Join(f.dir, "a", "testdata", "in.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a go file was touched, its content the same", mutate: func(t *testing.T, f *replayFixture) {
			t.Helper()
			age(t, filepath.Join(f.dir, "a", "a.go"), 10*time.Minute)
		}},
		{name: "a file outside the module a test reads changed", mutate: func(t *testing.T, f *replayFixture) {
			t.Helper()
			writeFiles(t, filepath.Dir(f.outside), map[string]string{filepath.Base(f.outside): "changed\n"})
		}},
		{name: "GOFLAGS asks for -count=1", goMisses: true, mutate: func(_ *testing.T, f *replayFixture) { f.setEnv("GOFLAGS=-count=1") }},
		{name: "a build flag that changes the compiled code", goMisses: true, mutate: func(_ *testing.T, f *replayFixture) { f.setEnv("GOFLAGS=-gcflags=all=-N") }},
		{name: "go clean -testcache ran", goMisses: true, mutate: func(t *testing.T, f *replayFixture) {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), "go", "clean", "-testcache")
			cmd.Dir, cmd.Env = f.dir, f.env.Environ
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go clean -testcache: %v\n%s", err, out)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var extra []string
			if c.name == "go clean -testcache ran" {
				extra = []string{"GOCACHE=" + t.TempDir()}
			}
			f := newReplayFixture(t, extra...)
			if ran, code, out := f.startsGoTest(t); ran || code != app.ExitOK {
				t.Fatalf("before the change the trusted run must skip go test: ran %v, exit %d\n%s", ran, code, out)
			}
			c.mutate(t, &f)
			if ran, _, out := f.startsGoTest(t); ran != c.goMisses {
				t.Fatalf("go test's cache misses: %v; the trusted run started go test: %v\n%s", c.goMisses, ran, out)
			}
		})
	}
}
