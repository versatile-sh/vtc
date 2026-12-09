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

func TestPopulatedCountsTheEntriesPerPackage(t *testing.T) {
	dir := t.TempDir()
	fill(t, dir, 10)
	for _, c := range []struct {
		packages, perPackage int
		want                 bool
	}{{packages: 100, perPackage: 4, want: true}, {packages: 100, perPackage: 25, want: true}, {packages: 100, perPackage: 26, want: false}} {
		if got := gocache.Populated(dir, c.packages, c.perPackage); got != c.want {
			t.Fatalf("Populated(%d packages, %d each) = %v, want %v", c.packages, c.perPackage, got, c.want)
		}
	}
}

func TestPopulatedIsFalseForACacheThatIsNotThere(t *testing.T) {
	empty := t.TempDir()
	for name, dir := range map[string]string{"missing": filepath.Join(empty, "none"), "empty": empty, "relative": "go-build", "unset": ""} {
		if gocache.Populated(dir, 1, 1) {
			t.Fatalf("%s cache reported populated", name)
		}
	}
}
