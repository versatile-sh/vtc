//go:build !unix

package timing

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

func withLock(path string, fn func() error) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create timing dir: %w", err)
	}
	lockPath := path + ".lock"
	var lf *os.File
	denied := 0
	for try := 0; try < 100000; try++ {
		lf, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
		if err == nil {
			break
		}
		if !lockHeld(err, lockPath, &denied) {
			return fmt.Errorf("open timing lock: %w", err)
		}
		runtime.Gosched()
	}
	if lf == nil {
		return errors.New("timing: lock busy")
	}
	defer func() {
		if cerr := lf.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close timing lock: %w", cerr)
		}
		if rerr := os.Remove(lockPath); rerr != nil && err == nil {
			err = fmt.Errorf("remove timing lock: %w", rerr)
		}
	}()
	return fn()
}

const deniedRetries = 100

func lockHeld(err error, lockPath string, denied *int) bool {
	if errors.Is(err, os.ErrExist) {
		return true
	}
	if !os.IsPermission(err) {
		return false
	}
	if _, statErr := os.Stat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
		return true
	}
	*denied++
	return *denied <= deniedRetries
}
