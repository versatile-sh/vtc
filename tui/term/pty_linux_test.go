package term

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/versatile-sh/shinsoku/core/tui"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

type screen struct {
	mu      sync.Mutex
	text    strings.Builder
	changed chan struct{}
}

func (s *screen) add(p []byte) {
	s.mu.Lock()
	s.text.Write(p)
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

func (s *screen) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !strings.Contains(s.String(), want) {
		select {
		case <-s.changed:
		case <-deadline:
			t.Fatalf("the terminal never showed %q; got %q", want, s.String())
		}
	}
}

func openPTY(t *testing.T, cols, rows uint16) (*os.File, *os.File, *screen) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	var unlock int32
	if err := ioctl(master.Fd(), syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		t.Fatal(err)
	}
	var n uint32
	if err := ioctl(master.Fd(), syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	resize(t, master, cols, rows)
	scr := &screen{changed: make(chan struct{}, 1)}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			scr.add(buf[:n])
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

func resize(t *testing.T, master *os.File, cols, rows uint16) {
	t.Helper()
	ws := winsize{Row: rows, Col: cols}
	if err := ioctl(master.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&ws)); err != nil {
		t.Fatal(err)
	}
}

func termios(t *testing.T, f *os.File) syscall.Termios {
	t.Helper()
	var tio syscall.Termios
	if err := ioctl(f.Fd(), getAttr, unsafe.Pointer(&tio)); err != nil {
		t.Fatal(err)
	}
	return tio
}

func TestPseudoTerminalEndToEnd(t *testing.T) {
	master, slave, scr := openPTY(t, 80, 24)
	if !IsTerminal(slave.Fd()) {
		t.Fatal("a pseudo-terminal is not a terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r.Fd()) {
		t.Fatal("a pipe is a terminal")
	}
	before := termios(t, slave)
	tty := TTY{Fd: slave.Fd()}
	if cols, rows, err := tty.Size(); err != nil || cols != 80 || rows != 24 {
		t.Fatalf("size %dx%d %v", cols, rows, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	resized := NotifyResize(ctx)
	cancelled := make(chan struct{}, 1)
	var clock time.Duration
	var mu sync.Mutex
	p := New(Config{
		In: slave, Out: slave, Console: tty, Resize: resized, Steps: []tui.Planned{{ID: "lint"}, {ID: "unit-tests"}},
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			clock += 100 * time.Millisecond
			return t0.Add(clock)
		},
		Cancel: func() { cancelled <- struct{}{} },
	})
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	scr.waitFor(t, "unit-tests")
	if raw := termios(t, slave); raw.Lflag&(syscall.ICANON|syscall.ECHO|syscall.ISIG) != 0 {
		t.Fatalf("the terminal is not raw: lflag %#x", raw.Lflag)
	}
	resize(t, master, 100, 30)
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatal(err)
	}
	scr.waitFor(t, "\x1b[30;1H")
	p.Started(port.Step{ID: "lint"})
	p.Finished(schema.StepRun{ID: "lint", Status: schema.StatusFailed, Reason: "exit 1", WallMS: 1500})
	p.Ended(schema.StatusFailed, 2*time.Second, 0, 0)
	scr.waitFor(t, "q quits and prints the summary")
	if _, err := master.Write([]byte("j")); err != nil {
		t.Fatal(err)
	}
	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not close the view")
	}
	scr.waitFor(t, leave)
	if after := termios(t, slave); after != before {
		t.Fatalf("the terminal was not restored:\nbefore %+v\nafter  %+v", before, after)
	}
	if len(cancelled) != 0 {
		t.Fatal("quitting an ended run cancelled it")
	}
}

func TestPseudoTerminalRestoredAfterPanic(t *testing.T) {
	_, slave, scr := openPTY(t, 80, 24)
	before := termios(t, slave)
	p := New(Config{In: slave, Out: slave, Console: TTY{Fd: slave.Fd()}, Now: func() time.Time { return t0 }, Cancel: func() {}})
	p.hook = func(ev tui.Event) {
		if _, ok := ev.(tui.Finished); ok {
			panic("boom")
		}
	}
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		_ = p.Run(context.Background())
	}()
	scr.waitFor(t, enter)
	p.Finished(schema.StepRun{ID: "x", Status: schema.StatusFailed})
	select {
	case got := <-done:
		if got != "boom" {
			t.Fatalf("recovered %v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the panic never came")
	}
	if after := termios(t, slave); after != before {
		t.Fatal("a panic left the terminal raw")
	}
	scr.waitFor(t, leave)
}
