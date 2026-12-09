package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/ci"
)

type callExec func(context.Context, port.Invocation) port.Outcome

func (f callExec) Execute(ctx context.Context, inv port.Invocation) port.Outcome { return f(ctx, inv) }

func resultIndex(path string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSuffix(filepath.Base(path), ".json"), "test-"))
	if err != nil {
		return -1
	}
	return n
}

func appendLog(path, line string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	closeErr := f.Close()
	return errors.Join(err, closeErr)
}

func waitForBoth(n *atomic.Int32, release chan struct{}, once *sync.Once, late *atomic.Bool) {
	if n.Add(1) == 2 {
		once.Do(func() { close(release) })
	}
	select {
	case <-release:
	case <-time.After(5 * time.Second):
		late.Store(true)
		once.Do(func() { close(release) })
	}
}

func TestWorkersBelowOneIsUsage(t *testing.T) {
	err := ciTestCmd(t.Context(), Env{}, []string{"--shard", "0", "--workers", "0"}, io.Discard, io.Discard)
	if err == nil || err.Error() != "--workers takes a count of at least 1" {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(testCommand.help(), "--workers <n>") {
		t.Fatal(testCommand.help())
	}
}

func TestCleanRecordDropsLaneLogs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"test-lane-0.log", "test-lane-1.log", "test-0.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanRecord(dir); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "test-lane-*.log"))
	if len(left) != 0 {
		t.Fatalf("lane logs left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, "test-0.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("test-0.json: %v", err)
	}
}

func TestLanesRunAtOnceAndKeepIndexOrder(t *testing.T) {
	var n atomic.Int32
	var late atomic.Bool
	var once sync.Once
	release := make(chan struct{})
	var mu sync.Mutex
	seen := map[string]bool{}
	ex := callExec(func(_ context.Context, inv port.Invocation) port.Outcome {
		mu.Lock()
		first := !seen[inv.Log]
		seen[inv.Log] = true
		mu.Unlock()
		if first {
			waitForBoth(&n, release, &once, &late)
		}
		k := resultIndex(inv.Results)
		if err := os.WriteFile(inv.Results, []byte(strconv.Itoa(k)+"\n"), 0o644); err != nil {
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 1, Reason: err.Error()}
		}
		if err := appendLog(inv.Log, strconv.Itoa(k)+"\n"); err != nil {
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 1, Reason: err.Error()}
		}
		return port.Outcome{Status: schema.StatusPassed, ExitCode: 10 + k}
	})
	env := Env{Now: time.Now, Temp: t.TempDir(), Registry: Registry{Executors: map[string]port.Executor{"local": ex}}}
	dir := t.TempDir()
	lanes := []ci.Lane{
		{Invocations: []ci.Invocation{{Packages: []string{"m/a"}}, {Packages: []string{"m/b"}}}},
		{Invocations: []ci.Invocation{{Packages: []string{"m/c"}, Run: "^TestX$", Tests: []string{"TestX"}}}},
	}
	var rec ci.Record
	stream, _, err := runShard(t.Context(), env, ciTarget{step: port.Step{ID: "test"}, flags: "-count=1"}, lanes, dir, 0, false, &rec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if late.Load() {
		t.Fatal("the two lanes' first invocations were not in flight together")
	}
	if !slices.Equal(rec.ExitCodes, []int{10, 11, 12}) {
		t.Fatalf("exit codes %v", rec.ExitCodes)
	}
	if string(stream) != "0\n1\n2\n" {
		t.Fatalf("stream %q", stream)
	}
	log, err := os.ReadFile(filepath.Join(dir, ci.LogFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(log) != "0\n1\n2\n" {
		t.Fatalf("test.log %q", log)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "test-lane-*.log"))
	if len(left) != 0 {
		t.Fatalf("lane logs left: %v", left)
	}
	if len(rec.Lanes) != 2 || !slices.Equal(rec.Lanes[0].Units, []string{"m/a", "m/b"}) || !slices.Equal(rec.Lanes[1].Units, []string{"m/c TestX"}) {
		t.Fatalf("lanes %+v", rec.Lanes)
	}
}

func TestAnErrorInOneLaneWaitsForTheOther(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var n atomic.Int32
	var late atomic.Bool
	var once sync.Once
	release := make(chan struct{})
	started := make(chan struct{})
	hold := make(chan struct{})
	ex := callExec(func(_ context.Context, inv port.Invocation) port.Outcome {
		waitForBoth(&n, release, &once, &late)
		if strings.HasSuffix(inv.Log, "test-lane-0.log") {
			cancel()
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 7}
		}
		close(started)
		<-hold
		if err := os.WriteFile(inv.Results, []byte("good\n"), 0o644); err != nil {
			return port.Outcome{Status: schema.StatusFailed, ExitCode: 1, Reason: err.Error()}
		}
		return port.Outcome{Status: schema.StatusPassed, ExitCode: 8}
	})
	env := Env{Now: time.Now, Temp: t.TempDir(), Registry: Registry{Executors: map[string]port.Executor{"local": ex}}}
	dir := t.TempDir()
	lanes := []ci.Lane{
		{Invocations: []ci.Invocation{{Packages: []string{"m/bad"}}}},
		{Invocations: []ci.Invocation{{Packages: []string{"m/good"}}}},
	}
	var rec ci.Record
	var stream []byte
	done := make(chan error, 1)
	go func() {
		var err error
		stream, _, err = runShard(ctx, env, ciTarget{step: port.Step{ID: "test"}, flags: "-count=1"}, lanes, dir, 1, false, &rec, nil)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the other lane did not start")
	}
	select {
	case err := <-done:
		t.Fatalf("runShard returned %v before the other lane finished", err)
	default:
	}
	close(hold)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runShard did not finish")
	}
	if late.Load() {
		t.Fatal("the two lanes' first invocations were not in flight together")
	}
	if !slices.Equal(rec.ExitCodes, []int{7, 8}) || string(stream) != "good\n" {
		t.Fatalf("codes %v stream %q", rec.ExitCodes, stream)
	}
	if len(rec.Lanes) != 2 || !slices.Equal(rec.Lanes[0].Units, []string{"m/bad"}) || !slices.Equal(rec.Lanes[1].Units, []string{"m/good"}) {
		t.Fatalf("lanes %+v", rec.Lanes)
	}
}
