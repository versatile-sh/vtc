//go:build unix

package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

const helperDir = "SHINSOKU_TEST_HELPER_DIR"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "go-test" || os.Args[1] == "go-keep") {
		environ := os.Environ()
		cwd, _ := os.Getwd()
		env := app.Env{Now: time.Now, Dir: cwd, Environ: environ, CPUs: 4, Registry: app.DefaultRegistry(environ)}
		os.Exit(app.Run(context.Background(), env, os.Args[1:], os.Stdout, os.Stderr))
	}
	if os.Getenv(fakeNpxEnv) == "1" {
		os.Exit(fakeNpx(os.Args[1:]))
	}
	if dir := os.Getenv(helperDir); dir != "" {
		environ := os.Environ()
		env := app.Env{Now: time.Now, Dir: dir, Environ: environ, CPUs: 4, Registry: app.DefaultRegistry(environ),
			Temp: os.Getenv("SHINSOKU_TEST_HELPER_TEMP"), Cache: os.Getenv("SHINSOKU_TEST_HELPER_CACHE")}
		os.Exit(app.Run(context.Background(), env, []string{"run"}, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

const ghostTest = `package g

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNoGhost(t *testing.T) {
	ghost := filepath.Join(os.Getenv("TMPDIR"), "ghost")
	if _, err := os.Stat(ghost); err == nil {
		t.Fatal("a ghost at start")
	}
	if os.Getenv("SECOND") == "" {
		if err := exec.Command("sh", "-c", "(sleep 3; echo old > \"$TMPDIR/ghost\") &").Run(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("MARK"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(5 * time.Second)
	if _, err := os.Stat(ghost); err == nil {
		t.Fatal("SAW-GHOST: a process of an earlier run wrote into this TMPDIR")
	}
}
`

func TestAKilledRunsSurvivingProcessNeverWritesIntoTheNextRunsTMPDIR(t *testing.T) {
	needGo(t)
	dir := tmpModule(t, map[string]string{"shinsoku.yml": goTestGateYML, "g/g.go": "package g\n", "g/g_test.go": ghostTest})
	mark := filepath.Join(t.TempDir(), "mark")
	env := withEnv(newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off"), "MARK="+mark)
	first := exec.Command(os.Args[0], "-test.run=^$")
	first.Env = append(append([]string(nil), env.Environ...), helperDir+"="+dir, "SHINSOKU_TEST_HELPER_TEMP="+env.Temp, "SHINSOKU_TEST_HELPER_CACHE="+env.Cache)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(mark); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = first.Process.Kill()
			t.Fatal("the first run never started its test")
		}
	}
	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait()
	r := cli(t, withEnv(env, "SECOND=1"), "run")
	locks, _ := filepath.Glob(filepath.Join(env.Temp, "shinsoku-*", "slots", "*", "check", "test#01", "0.lock"))
	for _, l := range locks {
		waitFree(t, l)
	}
	if r.code != 0 {
		t.Fatalf("the run after a killed one saw its orphan's writes: %s%s", r.stdout, r.stderr)
	}
}

func waitFree(t *testing.T, lock string) {
	t.Helper()
	f, err := os.Open(lock)
	if err != nil {
		return
	}
	defer f.Close()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return
		}
	}
}
