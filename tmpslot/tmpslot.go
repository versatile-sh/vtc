// Package tmpslot hands a step a temporary directory whose path stays the same from one run to the next, so tools
// that key a cache on that path (go test reads $TMPDIR) can replay; a lock per slot keeps two live runs apart.
package tmpslot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// MaxSlots bounds how many live runs can hold a directory under one base at the same time.
const MaxSlots = 64

var errBusy = errors.New("slot held by another process")

// Slot is an emptied directory held under an exclusive lock until Release and every process given Hold exit.
type Slot struct {
	Path string
	lock *os.File
	name string
}

// Acquire locks the first slot under base that no live process holds (base/0, then base/1, …) and can be emptied,
// and returns it empty; a lone run therefore always gets base/0, and a lock left by a dead process is free.
func Acquire(base string) (*Slot, error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", base, err)
	}
	var last error
	for n := range MaxSlots {
		path := filepath.Join(base, strconv.Itoa(n))
		lock, err := tryLock(path + ".lock")
		if errors.Is(err, errBusy) {
			continue
		}
		if err != nil {
			last = err
			continue
		}
		s := &Slot{Path: path, lock: lock, name: path + ".lock"}
		if err := empty(path); err != nil {
			_ = s.Release()
			last = err
			continue
		}
		return s, nil
	}
	if last != nil {
		return nil, fmt.Errorf("no temporary directory under %s could be locked and emptied: %w", base, last)
	}
	return nil, fmt.Errorf("all %d temporary directories under %s are held by other runs", MaxSlots, base)
}

// Keep locks the first slot under base that no live process holds, like Acquire, but returns it as the last holder left it.
func Keep(base string) (*Slot, error) {
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", base, err)
	}
	for n := range MaxSlots {
		path := filepath.Join(base, strconv.Itoa(n))
		lock, err := tryLock(path + ".lock")
		if errors.Is(err, errBusy) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := &Slot{Path: path, lock: lock, name: path + ".lock"}
		if err := os.MkdirAll(path, 0o700); err != nil {
			_ = s.Release()
			return nil, err
		}
		return s, nil
	}
	return nil, fmt.Errorf("all %d directories under %s are held by other runs", MaxSlots, base)
}

// Peek locks slot n under base as it was left, when it exists and no live process holds it; ok is false otherwise.
func Peek(base string, n int) (s *Slot, ok bool) {
	path := filepath.Join(base, strconv.Itoa(n))
	if _, err := os.Lstat(path); err != nil {
		return nil, false
	}
	if _, err := os.Lstat(path + ".lock"); err != nil {
		return nil, false
	}
	lock, err := tryLock(path + ".lock")
	if err != nil {
		return nil, false
	}
	return &Slot{Path: path, lock: lock, name: path + ".lock"}, true
}

func empty(path string) error {
	if err := RemoveAll(path); err != nil {
		return err
	}
	return os.Mkdir(path, 0o700)
}

// Hold is the open lock file; a process that inherits it keeps the slot held until it exits.
func (s *Slot) Hold() *os.File {
	return s.lock
}

// Release frees the slot for the next run once no process given Hold still runs; the directory stays as the step
// left it until the next Acquire empties it.
func (s *Slot) Release() error {
	return unlock(s.lock, s.name)
}

// Prune removes the free, empty slots of base other than slot 0, with their lock files.
func Prune(base string) {
	for n := 1; n < MaxSlots; n++ {
		path := filepath.Join(base, strconv.Itoa(n))
		if _, err := os.Lstat(path + ".lock"); err != nil {
			continue
		}
		lock, err := tryLock(path + ".lock")
		if err != nil {
			continue
		}
		if entries, err := os.ReadDir(path); (err == nil && len(entries) == 0) || errors.Is(err, fs.ErrNotExist) {
			_ = lock.Close()
			_ = os.Remove(path + ".lock")
			_ = os.Remove(path)
			continue
		}
		_ = unlock(lock, path+".lock")
	}
}

// RemoveAll removes path like os.RemoveAll, first making every directory below it writable, so a read-only folder a
// step left behind (go's module cache, a fixture) cannot stop the removal; it never follows a symbolic link.
func RemoveAll(path string) error {
	if err := os.RemoveAll(path); err == nil {
		return nil
	}
	writable(path)
	return os.RemoveAll(path)
}

func writable(path string) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return
	}
	if info.Mode().Perm()&0o700 != 0o700 {
		_ = os.Chmod(path, info.Mode().Perm()|0o700)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			writable(filepath.Join(path, e.Name()))
		}
	}
}
