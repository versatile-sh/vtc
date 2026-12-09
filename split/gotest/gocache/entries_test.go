package gocache_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/shinsoku/split/gotest/gocache"
)

func fill(t *testing.T, dir string, perFolder int) {
	t.Helper()
	for _, name := range []string{"00", "40", "80", "c0"} {
		folder := filepath.Join(dir, name)
		if err := os.MkdirAll(folder, 0o750); err != nil {
			t.Fatal(err)
		}
		for i := range perFolder {
			if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("%s%04d-a", name, i)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestEntriesEstimatesFromFourFolders(t *testing.T) {
	dir := t.TempDir()
	fill(t, dir, 10)
	if got, want := gocache.Entries(dir), 4*10*64; got != want {
		t.Fatalf("Entries = %d, want %d", got, want)
	}
}

func TestEntriesIsZeroForACacheThatIsNotThere(t *testing.T) {
	empty := t.TempDir()
	for name, dir := range map[string]string{"missing": filepath.Join(empty, "none"), "empty": empty, "relative": "go-build", "unset": ""} {
		if got := gocache.Entries(dir); got != 0 {
			t.Fatalf("%s cache: Entries = %d, want 0", name, got)
		}
	}
}
