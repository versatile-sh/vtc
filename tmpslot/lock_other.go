//go:build !unix

package tmpslot

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

var started = time.Now()

func tryLock(name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Clean(name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		return f, nil
	}
	if !lockHeld(err) {
		return nil, err
	}
	info, serr := os.Stat(name)
	if serr != nil || !info.ModTime().Before(started) || os.Remove(name) != nil {
		return nil, errBusy
	}
	f, err = os.OpenFile(filepath.Clean(name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if lockHeld(err) {
		return nil, errBusy
	}
	return f, err
}

func lockHeld(err error) bool {
	return errors.Is(err, os.ErrExist) || os.IsPermission(err)
}

func unlock(f *os.File, name string) error {
	cerr := f.Close()
	old := time.Unix(1, 0)
	if err := os.Chtimes(name, old, old); err != nil {
		return err
	}
	return cerr
}

// Root returns <temp>/shinsoku, created with mode 0700; it refuses a root that is a symbolic link or not a directory.
func Root(temp string) (string, error) {
	root := filepath.Join(temp, "shinsoku")
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("refused " + root + ": it is not a plain directory (fix: remove it)")
	}
	return root, nil
}
