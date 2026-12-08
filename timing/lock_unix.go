//go:build unix

package timing

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func withLock(path string, fn func() error) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create timing dir: %w", err)
	}
	var lf *os.File
	lf, err = os.Open(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open timing lock: %w", err)
	}
	defer func() {
		if cerr := lf.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close timing lock: %w", cerr)
		}
	}()
	if err = syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock timing file: %w", err)
	}
	defer func() {
		if uerr := syscall.Flock(int(lf.Fd()), syscall.LOCK_UN); uerr != nil && err == nil {
			err = fmt.Errorf("unlock timing file: %w", uerr)
		}
	}()
	return fn()
}
