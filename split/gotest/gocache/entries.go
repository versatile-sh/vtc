package gocache

import (
	"os"
	"path/filepath"
)

var sampled = []string{"00", "40", "80", "c0"}

const sampleShare = 256 / 4

// Entries estimates how many entries the go build cache in dir holds, from four of its 256 folders; a missing,
// relative or unreadable cache holds none.
func Entries(dir string) int {
	if dir == "" || !filepath.IsAbs(dir) {
		return 0
	}
	entries := 0
	for _, name := range sampled {
		list, err := os.ReadDir(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		entries += len(list)
	}
	return entries * sampleShare
}
