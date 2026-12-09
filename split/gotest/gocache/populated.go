package gocache

import (
	"os"
	"path/filepath"
)

var sampled = []string{"00", "40", "80", "c0"}

const sampleShare = 256 / 4

// Populated reports whether the go build cache in dir holds at least perPackage entries for each of packages
// packages, estimated from four of its 256 folders; a missing or unreadable cache is not populated.
func Populated(dir string, packages, perPackage int) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	entries := 0
	for _, name := range sampled {
		list, err := os.ReadDir(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		entries += len(list)
	}
	return entries*sampleShare >= packages*perPackage
}
