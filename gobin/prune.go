package gobin

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/versatile-sh/shinsoku/tmpslot"
)

const (
	pruneEvery = time.Hour
	keepFor    = 7 * 24 * time.Hour
	keepBytes  = 2 << 30
	pruneStamp = "pruned"
)

type kept struct {
	base string
	n    int
	path string
	used time.Time
	size int64
}

func pruneDue(root string, now time.Time) bool {
	stamp := filepath.Join(root, pruneStamp)
	if fi, err := os.Stat(stamp); err == nil && now.Sub(fi.ModTime()) < pruneEvery {
		return false
	}
	if os.WriteFile(stamp, nil, 0o600) != nil {
		return false
	}
	_ = os.Chtimes(stamp, now, now)
	return true
}

func prune(root string, now time.Time, maxAge time.Duration, maxBytes int64) {
	bases, _ := os.ReadDir(root)
	var all []kept
	seen := map[fileID]bool{}
	var total int64
	for _, b := range bases {
		if !b.IsDir() {
			continue
		}
		base := filepath.Join(root, b.Name())
		for n := range tmpslot.MaxSlots {
			fi, err := os.Lstat(filepath.Join(base, slotName(n)))
			if err != nil {
				continue
			}
			k := kept{base: base, n: n, path: filepath.Join(base, slotName(n)), used: fi.ModTime()}
			k.size = size(k.path, seen)
			total += k.size
			all = append(all, k)
		}
	}
	slices.SortFunc(all, func(a, b kept) int { return a.used.Compare(b.used) })
	for _, k := range all {
		if now.Sub(k.used) <= maxAge && total <= maxBytes {
			break
		}
		if drop(k) {
			total -= k.size
		}
	}
}

func drop(k kept) bool {
	s, ok := tmpslot.Peek(k.base, k.n)
	if !ok {
		return false
	}
	defer func() { _ = s.Release() }()
	if tmpslot.RemoveAll(k.path) != nil {
		return false
	}
	_ = os.Remove(k.path + ".lock")
	return true
}

func size(dir string, seen map[fileID]bool) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if id, ok := idOf(fi); ok {
			if seen[id] {
				return nil
			}
			seen[id] = true
		}
		n += fi.Size()
		return nil
	})
	return n
}

func slotName(n int) string { return strconv.Itoa(n) }
