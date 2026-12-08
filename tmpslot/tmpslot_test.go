package tmpslot_test

import (
	"os"
	"path/filepath"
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
