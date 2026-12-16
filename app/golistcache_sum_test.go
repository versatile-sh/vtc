package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestACachedListThatNoLongerMatchesItsSumIsNotTrusted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "list")
	entry := listEntry{Stamps: "s", Content: "c"}
	writeListCache(file, entry, []byte("a/b\nc/d\n"))
	if _, out, ok := readListCache(file); !ok || string(out) != "a/b\nc/d\n" {
		t.Fatalf("intact entry not read: ok=%v out=%q", ok, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]byte{
		"truncated": data[:len(data)-4],
		"flipped":   append(append([]byte{}, data[:len(data)-2]...), 'X', '\n'),
		"appended":  append(append([]byte{}, data...), []byte("e/f\n")...),
	} {
		if err := os.WriteFile(file, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := readListCache(file); ok {
			t.Errorf("%s list was trusted", name)
		}
	}
}
