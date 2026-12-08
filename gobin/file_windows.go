//go:build windows

package gobin

import (
	"errors"
	"io"
	"os"
)

func testSuffix() string { return ".test.exe" }

func replaceFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil {
		return nil
	}
	if rm := os.Remove(to); rm != nil && !errors.Is(rm, os.ErrNotExist) {
		return err
	}
	return os.Rename(from, to)
}

func plantCached(kept, out string) (cachedPlant, error) {
	in, err := os.Open(kept)
	if err != nil {
		return cachedPlant{}, err
	}
	defer in.Close()
	dst, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return cachedPlant{}, err
	}
	_, copyErr := io.Copy(dst, in)
	closeErr := dst.Close()
	if copyErr != nil {
		return cachedPlant{}, copyErr
	}
	if closeErr != nil {
		return cachedPlant{}, closeErr
	}
	info, err := os.Lstat(out)
	if err != nil {
		return cachedPlant{}, err
	}
	return cachedPlant{info: info}, nil
}

func outputReplaced(p cachedPlant, out string) (bool, error) {
	fi, err := os.Lstat(out)
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	if p.info == nil {
		return true, nil
	}
	if !os.SameFile(p.info, fi) || fi.Size() != p.info.Size() || !fi.ModTime().Equal(p.info.ModTime()) {
		return true, nil
	}
	return false, nil
}
