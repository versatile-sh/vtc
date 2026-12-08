package gobin_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/gobin"
	"github.com/versatile-sh/shinsoku/tmpslot"
)

func keptSlot(t *testing.T, root, key string, n, bytes int, used time.Time) string {
	t.Helper()
	slot := filepath.Join(root, key, strconv.Itoa(n))
	if err := os.MkdirAll(filepath.Join(slot, "0"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(slot, "0"), "p"+testSuffix(), strings.Repeat("x", bytes))
	lock := filepath.Join(root, key, strconv.Itoa(n)+".lock")
	write(t, filepath.Dir(lock), filepath.Base(lock), "")
	if err := os.Chtimes(lock, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(slot, used, used); err != nil {
		t.Fatal(err)
	}
	return slot
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestPruneDropsFoldersUnusedForTooLongButNeverOneARunHolds(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	old, recent := keptSlot(t, root, "a", 0, 10, now.Add(-30*24*time.Hour)), keptSlot(t, root, "a", 1, 10, now)
	busy := keptSlot(t, root, "b", 0, 10, now.Add(-30*24*time.Hour))
	held, err := tmpslot.Keep(filepath.Join(root, "b"))
	if err != nil || held.Path != busy {
		t.Fatalf("held %v (%v), want %s", held, err, busy)
	}
	defer func() { _ = held.Release() }()
	gobin.Prune(root, now, 7*24*time.Hour, 1<<30)
	if present(old) || runtime.GOOS != "windows" && present(old+".lock") {
		t.Fatal("a folder unused for 30 days was kept")
	}
	if !present(recent) || !present(busy) {
		t.Fatal("pruned a folder used now or one a live run holds")
	}
}

func TestPruneDropsTheLeastRecentlyUsedFoldersUntilUnderTheSizeCap(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	oldest := keptSlot(t, root, "a", 0, 100, now.Add(-3*time.Hour))
	middle := keptSlot(t, root, "b", 0, 100, now.Add(-2*time.Hour))
	newest := keptSlot(t, root, "a", 1, 100, now.Add(-time.Hour))
	gobin.Prune(root, now, 7*24*time.Hour, 250)
	if present(oldest) || !present(middle) || !present(newest) {
		t.Fatalf("after pruning to 250 bytes: oldest %v, middle %v, newest %v; want only the oldest gone", present(oldest), present(middle), present(newest))
	}
}
