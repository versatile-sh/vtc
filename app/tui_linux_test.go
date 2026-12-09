package app_test

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/versatile-sh/shinsoku/app"
)

type screen struct {
	mu      sync.Mutex
	text    strings.Builder
	changed chan struct{}
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

func (s *screen) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(2 * time.Minute)
	for !strings.Contains(s.String(), want) {
		select {
		case <-s.changed:
		case <-deadline:
			t.Fatalf("the terminal never showed %q; got %q", want, s.String())
		}
	}
}

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

func openPTY(t *testing.T) (*os.File, *os.File, *screen) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	var unlock int32
	var n uint32
	if err := ioctl(master.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		t.Fatal(err)
	}
	if err := ioctl(master.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	size := [4]uint16{40, 120, 0, 0}
	if err := ioctl(master.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&size)); err != nil {
		t.Fatal(err)
	}
	scr := &screen{changed: make(chan struct{}, 1)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			scr.mu.Lock()
			scr.text.Write(buf[:n])
			scr.mu.Unlock()
			select {
			case scr.changed <- struct{}{}:
			default:
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = master.Close()
		_ = slave.Close()
	})
	return master, slave, scr
}

func terminalEnv(env app.Env, slave *os.File) app.Env {
	var environ []string
	for _, kv := range env.Environ {
		if !strings.HasPrefix(kv, "CI=") && !strings.HasPrefix(kv, "TERM=") && !strings.HasPrefix(kv, "NO_COLOR=") {
			environ = append(environ, kv)
		}
	}
	env.Environ = append(environ, "TERM=xterm-256color")
	env.Terminal = slave
	return env
}

const brokenTest = "package b\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken on purpose\") }\n"

func splitProjectFile() string {
	return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n"
}

func TestInteractiveRunShowsTheFailureAndKeepsTheExitCode(t *testing.T) {
	_, env := goModule(t, map[string]string{"a/a_test.go": passing, "b/b_test.go": brokenTest, "shinsoku.yml": splitProjectFile()})
	master, slave, scr := openPTY(t)
	env = terminalEnv(env, slave)
	var stderr bytes.Buffer
	code := make(chan int, 1)
	go func() { code <- app.Run(t.Context(), env, []string{"run", "--jobs", "2"}, slave, &stderr) }()
	scr.waitFor(t, "b_test.go:5: broken on purpose")
	scr.waitFor(t, "q quits and prints the summary")
	if _, err := master.Write([]byte("\t\r")); err != nil {
		t.Fatal(err)
	}
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	if got := <-code; got != app.ExitFail {
		t.Fatalf("exit %d, stderr %s", got, stderr.String())
	}
	for _, want := range []string{"failures 1", "TestBroken", "\x1b[?1049l", "summary  wall", "slowest shard test#"} {
		scr.waitFor(t, want)
	}
}

func TestInteractiveRunClosesWhenItPasses(t *testing.T) {
	_, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": splitProjectFile()})
	_, slave, scr := openPTY(t)
	env = terminalEnv(env, slave)
	var stderr bytes.Buffer
	if got := app.Run(t.Context(), env, []string{"run", "--jobs", "2"}, slave, &stderr); got != app.ExitOK {
		t.Fatalf("exit %d, stderr %s", got, stderr.String())
	}
	for _, want := range []string{"\x1b[?1049h", "\x1b[?1049l", "summary  wall", "PASSED in"} {
		scr.waitFor(t, want)
	}
}
