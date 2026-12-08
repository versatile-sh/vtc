//go:build unix

package tmpslot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func tryLock(name string) (*os.File, error) {
	for range MaxSlots {
		f, err := os.OpenFile(filepath.Clean(name), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		for {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if !errors.Is(err, syscall.EINTR) {
				break
			}
		}
		if err != nil {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errBusy
			}
			return nil, err
		}
		held, herr := f.Stat()
		named, nerr := os.Stat(name)
		if herr == nil && nerr == nil && os.SameFile(held, named) {
			return f, nil
		}
		_ = f.Close()
	}
	return nil, errBusy
}

func unlock(f *os.File, _ string) error {
	return f.Close()
}

// Root returns <temp>/shinsoku-<uid>, created with mode 0700; it refuses a root that is a symbolic link, not a
// directory, owned by another user or open to others, so no other user can steer what a run empties.
func Root(temp string) (string, error) {
	uid := os.Getuid()
	root := filepath.Join(temp, "shinsoku-"+strconv.Itoa(uid))
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("create %s: %w", root, err)
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case info.Mode()&os.ModeSymlink != 0 || !info.IsDir():
		return "", fmt.Errorf("refused %s: it is not a plain directory (fix: remove it)", root)
	case !ok || int(st.Uid) != uid:
		return "", fmt.Errorf("refused %s: it is owned by another user (fix: remove it, or set TMPDIR to a folder of your own)", root)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("refused %s: other users can open it, mode %v (fix: chmod 700 it)", root, info.Mode().Perm())
	}
	return root, nil
}
