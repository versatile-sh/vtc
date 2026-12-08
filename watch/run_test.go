package watch_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/core/watchloop"
	"github.com/versatile-sh/shinsoku/watch"
)

type fakeWatcher struct{ emit chan func([]string) }

func (f fakeWatcher) Watch(ctx context.Context, emit func([]string)) error {
	f.emit <- emit
	<-ctx.Done()
	return nil
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func now() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }

func immediately(time.Duration) <-chan time.Time {
	c := make(chan time.Time, 1)
	c <- now()
	return c
}

func TestChangeRestartsARunningProcessAndInterruptLeavesNoOrphan(t *testing.T) {
	w := fakeWatcher{emit: make(chan func([]string), 1)}
	pids := make(chan int, 4)
	var mu sync.Mutex
	var cmds []*exec.Cmd
	s := watch.Session{
		Watcher: w,
		Load: func(context.Context) (watchloop.Config, error) {
			return watchloop.Config{Tasks: []string{"api"}, Select: func([]string) []string { return []string{"api"} }}, nil
		},
		Run: func(ctx context.Context, task string) error {
			cmd := exec.CommandContext(ctx, "sleep", "30")
			if err := cmd.Start(); err != nil {
				return err
			}
			mu.Lock()
			cmds = append(cmds, cmd)
			mu.Unlock()
			pids <- cmd.Process.Pid
			return cmd.Wait()
		},
		Now: now, After: immediately, Out: &syncBuffer{},
	}
	ctx, interrupt := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- s.Watch(ctx) }()
	emit := <-w.emit
	first := <-pids
	emit([]string{"api/a.go"})
	second := <-pids
	if first == second {
		t.Fatal("the change did not start a new process")
	}
	interrupt()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, c := range cmds {
		if c.ProcessState == nil {
			t.Fatalf("process %d was never waited for", c.Process.Pid)
		}
		if err := syscall.Kill(c.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("process %d still exists after Watch returned: %v", c.Process.Pid, err)
		}
	}
	out := s.Out.(*syncBuffer).String()
	for _, line := range []string{"start    api  (first run)", "stopped  api", "start    api  (api/a.go changed)"} {
		if !strings.Contains(out, line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
}

func TestAWatcherFailureEndsTheSession(t *testing.T) {
	s := watch.Session{
		Watcher: failing{},
		Load: func(context.Context) (watchloop.Config, error) {
			return watchloop.Config{Tasks: []string{"api"}, Select: func([]string) []string { return nil }}, nil
		},
		Run: func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() },
		Now: now, After: immediately, Out: &syncBuffer{},
	}
	if err := s.Watch(t.Context()); err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("err %v, want the watcher failure", err)
	}
}

type failing struct{}

func (failing) Watch(context.Context, func([]string)) error { return errors.New("disk gone") }
