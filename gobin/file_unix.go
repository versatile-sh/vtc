//go:build unix

package gobin

import "os"

type cachedPlant struct{}

func testSuffix() string { return ".test" }

func replaceFile(from, to string) error { return os.Rename(from, to) }

func plantCached(kept, out string) (cachedPlant, error) {
	return cachedPlant{}, os.Symlink(kept, out)
}

func outputReplaced(_ cachedPlant, out string) (bool, error) {
	fi, err := os.Lstat(out)
	if err != nil {
		return false, err
	}
	return fi.Mode().IsRegular(), nil
}
