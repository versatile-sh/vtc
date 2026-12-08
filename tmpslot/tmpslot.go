// Package tmpslot hands a step a temporary directory whose path stays the same from one run to the next, so tools
// that key a cache on that path (go test reads $TMPDIR) can replay; a lock per slot keeps two live runs apart.
package tmpslot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// MaxSlots bounds how many live runs can hold a directory under one base at the same time.
const MaxSlots = 64

var errBusy = errors.New("slot held by another process")

// Slot is an emptied directory held under an exclusive lock until Release.
type Slot struct {
	Path string
	lock *os.File
	name string
}

// Acquire locks the first slot under base that no live process holds (base/0, then base/1, …), empties its
// directory and returns it; a lone run therefore always gets base/0, and a lock left by a dead process is free.
func Acquire(base string) (*Slot, error) {
	if err := os.MkdirAll(base, 0o750); err != nil {
		return nil, fmt.Errorf("create %s: %w", base, err)
	}
	for n := range MaxSlots {
		path := filepath.Join(base, strconv.Itoa(n))
		lock, err := tryLock(path + ".lock")
		if errors.Is(err, errBusy) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		s := &Slot{Path: path, lock: lock, name: path + ".lock"}
		if err := empty(path); err != nil {
			_ = s.Release()
			return nil, fmt.Errorf("empty %s: %w", path, err)
		}
		return s, nil
	}
	return nil, fmt.Errorf("all %d temporary directories under %s are held by other runs", MaxSlots, base)
}

func empty(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	return os.Mkdir(path, 0o750)
}

// Release frees the slot for the next run; the directory stays as the step left it until the next Acquire empties it.
func (s *Slot) Release() error {
	return unlock(s.lock, s.name)
}
