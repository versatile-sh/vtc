//go:build !unix

package timing

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestLockHeldTellsABusyLockFromAPermissionError(t *testing.T) {
	dir := t.TempDir()
	held := filepath.Join(dir, "held.lock")
	if err := os.WriteFile(held, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.lock")
	denied := &fs.PathError{Op: "open", Path: missing, Err: fs.ErrPermission}
	var count int
	for range deniedRetries {
		if !lockHeld(denied, missing, &count) {
			t.Fatal("a permission error with no lock file failed at once, though a lock just deleted on Windows denies its open for a moment")
		}
	}
	if lockHeld(denied, missing, &count) {
		t.Fatal("a permission error that lasts with no lock file was taken for a busy lock, so withLock would spin 100000 times instead of failing")
	}
	var none int
	if !lockHeld(&fs.PathError{Op: "open", Path: held, Err: fs.ErrPermission}, held, &none) || none != 0 {
		t.Fatal("a permission error on a lock file being removed was not taken for a busy lock")
	}
	if !lockHeld(&fs.PathError{Op: "open", Path: held, Err: fs.ErrExist}, held, &none) {
		t.Fatal("an existing lock file was not taken for a busy lock")
	}
}
