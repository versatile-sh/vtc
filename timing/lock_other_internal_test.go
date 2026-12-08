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
	if lockHeld(denied, missing) {
		t.Fatal("a permission error with no lock file was taken for a busy lock, so withLock would spin instead of failing")
	}
	if !lockHeld(&fs.PathError{Op: "open", Path: held, Err: fs.ErrPermission}, held) {
		t.Fatal("a permission error on a lock file being removed was not taken for a busy lock")
	}
	if !lockHeld(&fs.PathError{Op: "open", Path: held, Err: fs.ErrExist}, held) {
		t.Fatal("an existing lock file was not taken for a busy lock")
	}
}
