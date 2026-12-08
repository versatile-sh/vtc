package tmpslot_test

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/versatile-sh/shinsoku/tmpslot"
)

func acquire(t *testing.T, base string) *tmpslot.Slot {
	t.Helper()
	s, err := tmpslot.Acquire(base)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func release(t *testing.T, s *tmpslot.Slot) {
	t.Helper()
	if err := s.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestALoneRunGetsTheSamePathEveryTime(t *testing.T) {
	base := filepath.Join(t.TempDir(), "gate", "step")
	first := acquire(t, base)
	release(t, first)
	second := acquire(t, base)
	release(t, second)
	if first.Path != second.Path || first.Path != filepath.Join(base, "0") {
		t.Fatalf("paths %q and %q, want both %q", first.Path, second.Path, filepath.Join(base, "0"))
	}
}

func TestHeldSlotsAreNeverShared(t *testing.T) {
	base := t.TempDir()
	held := make([]*tmpslot.Slot, 3)
	seen := map[string]bool{}
	for i := range held {
		held[i] = acquire(t, base)
		if seen[held[i].Path] {
			t.Fatalf("slot %q handed out twice while held", held[i].Path)
		}
		seen[held[i].Path] = true
	}
	if held[2].Path != filepath.Join(base, "2") {
		t.Fatalf("third holder got %q, want the first free slot %q", held[2].Path, filepath.Join(base, "2"))
	}
	release(t, held[1])
	again := acquire(t, base)
	if again.Path != filepath.Join(base, "1") {
		t.Fatalf("after slot 1 was freed got %q, want it back", again.Path)
	}
	for _, s := range []*tmpslot.Slot{held[0], held[2], again} {
		release(t, s)
	}
}

func TestTheDirectoryIsEmptyAtStart(t *testing.T) {
	base := t.TempDir()
	s := acquire(t, base)
	if err := os.MkdirAll(filepath.Join(s.Path, "left", "over"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Path, "left", "over", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	release(t, s)
	again := acquire(t, base)
	defer release(t, again)
	entries, err := os.ReadDir(again.Path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("slot %q holds %v (err %v), want an empty directory", again.Path, entries, err)
	}
}

func TestAllSlotsHeldIsAnError(t *testing.T) {
	base := t.TempDir()
	var held []*tmpslot.Slot
	for range tmpslot.MaxSlots {
		held = append(held, acquire(t, base))
	}
	if _, err := tmpslot.Acquire(base); err == nil {
		t.Fatal("acquire with every slot held must fail")
	}
	for _, s := range held {
		release(t, s)
	}
}

func TestAReadOnlyFolderLeftInASlotIsEmptiedOnTheNextAcquire(t *testing.T) {
	base := t.TempDir()
	s := acquire(t, base)
	rod := filepath.Join(s.Path, "rod")
	if err := os.MkdirAll(filepath.Join(rod, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rod, "deep", "f"), []byte("z"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(rod, "deep"), rod} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	release(t, s)
	again := acquire(t, base)
	defer release(t, again)
	if entries, err := os.ReadDir(again.Path); again.Path != s.Path || err != nil || len(entries) != 0 {
		t.Fatalf("got %q holding %v (err %v), want %q emptied", again.Path, entries, err, s.Path)
	}
}

func TestRemoveAllNeverFollowsASymbolicLink(t *testing.T) {
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(outside, 0o755) }()
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := tmpslot.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(outside)
	if err != nil || info.Mode().Perm() != 0o555 {
		t.Fatalf("the link's target %v (err %v) must stay as it was", info.Mode(), err)
	}
}

func TestPruneRemovesFreeEmptySlotsAboveZero(t *testing.T) {
	base := t.TempDir()
	held := []*tmpslot.Slot{acquire(t, base), acquire(t, base), acquire(t, base), acquire(t, base)}
	if err := os.WriteFile(filepath.Join(held[2].Path, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range held[:3] {
		release(t, s)
	}
	tmpslot.Prune(base)
	for n, want := range []bool{true, false, true, true} {
		_, err := os.Stat(filepath.Join(base, strconv.Itoa(n)+".lock"))
		if (err == nil) != want {
			t.Fatalf("slot %d lock present %v, want %v (0 stays, a free empty one goes, a non-empty or held one stays)", n, err == nil, want)
		}
	}
	release(t, held[3])
}

func TestKeepHandsBackWhatTheLastHolderLeftAndNeverSharesASlot(t *testing.T) {
	base := t.TempDir()
	first, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first.Path, "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	other, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	if other.Path == first.Path {
		t.Fatalf("slot %q handed out twice while held", first.Path)
	}
	release(t, other)
	release(t, first)
	again, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	defer release(t, again)
	if _, err := os.Stat(filepath.Join(again.Path, "kept")); again.Path != first.Path || err != nil {
		t.Fatalf("got %q (%v), want %q with its file kept", again.Path, err, first.Path)
	}
}

func TestPeekTakesOnlyAFreeSlotThatExists(t *testing.T) {
	base := t.TempDir()
	if _, ok := tmpslot.Peek(base, 0); ok {
		t.Fatal("peeked a slot that was never made")
	}
	held, err := tmpslot.Keep(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tmpslot.Peek(base, 0); ok {
		t.Fatal("peeked a slot another holder has")
	}
	release(t, held)
	got, ok := tmpslot.Peek(base, 0)
	if !ok || got.Path != held.Path {
		t.Fatalf("got %v, %v: a free slot must be peeked as it was left", got, ok)
	}
	release(t, got)
	if _, err := os.Stat(filepath.Join(base, "1.lock")); err == nil {
		t.Fatal("peek created a lock for a slot that does not exist")
	}
}
