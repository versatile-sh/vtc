//go:build windows

package gobin

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
)

type cachedPlant struct {
	info os.FileInfo
	kept string
}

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
	return cachedPlant{info: info, kept: kept}, nil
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
	if fi.Size() != p.info.Size() {
		return true, nil
	}
	if os.SameFile(p.info, fi) && fi.ModTime().Equal(p.info.ModTime()) {
		return false, nil
	}
	same, err := sameContent(p.kept, out)
	return !same || err != nil, nil
}

func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(filepath.Clean(a))
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(filepath.Clean(b))
	if err != nil {
		return false, err
	}
	defer fb.Close()
	bufA, bufB := make([]byte, 1<<16), make([]byte, 1<<16)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			return true, nil
		}
	}
}
