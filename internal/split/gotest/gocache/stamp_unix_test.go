//go:build linux || darwin

package gocache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func twoStats(t *testing.T, path string) string {
	t.Helper()
	var out string
	for _, stat := range []func(string) (fs.FileInfo, error){os.Stat, os.Lstat} {
		info, err := stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			out += "absent;"
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		st := info.Sys().(*syscall.Stat_t)
		out += fmt.Sprintf("%d %d %o %d %d %d;", st.Dev, st.Ino, uint32(info.Mode()), info.Size(), info.ModTime().UnixNano(), changeTime(st).UnixNano())
	}
	return out
}

func TestAStampSaysWhatAStatAndAnLstatSay(t *testing.T) {
	dir := t.TempDir()
	file, link, broken := filepath.Join(dir, "file"), filepath.Join(dir, "link"), filepath.Join(dir, "broken")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{link: file, broken: filepath.Join(dir, "gone")} {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{file, dir, link, broken, filepath.Join(dir, "gone"), filepath.Join(dir, "gone", "deep")} {
		if got, _, ok := Stamp(path); !ok || got != twoStats(t, path) {
			t.Errorf("%s: stamp %q, two stats %q", path, got, twoStats(t, path))
		}
	}
	if _, _, ok := Stamp(filepath.Join(file, "below")); ok {
		t.Error("a path below a file was stamped, want no stamp: its lstat fails")
	}
}
