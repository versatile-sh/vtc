//go:build !unix

package tmpslot

import (
	"errors"
	"os"
	"path/filepath"
)

func tryLock(name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Clean(name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil, errBusy
	}
	return f, err
}

func unlock(f *os.File, name string) error {
	cerr := f.Close()
	if err := os.Remove(name); err != nil {
		return err
	}
	return cerr
}
