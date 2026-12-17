package resultcache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	installRecords = append([]string{".yarn-state.yml"}, installState...)
	packageStores  = []string{".pnpm", ".store"}
)

func installedAt(modules string) time.Time {
	var at time.Time
	for _, name := range installRecords {
		if info, err := os.Stat(filepath.Join(modules, name)); err == nil && info.ModTime().After(at) {
			at = info.ModTime()
		}
	}
	return at
}

func (a *ambient) edited(modules string) error {
	entries, err := os.ReadDir(modules)
	if err != nil {
		return absent(err)
	}
	since := installedAt(modules)
	entries = slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		return !e.IsDir() && e.Type()&fs.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") && !slices.Contains(packageStores, e.Name())
	})
	found, errs := make([][]string, len(entries)), make([]error, len(entries))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), 8, len(entries)) {
		wg.Go(func() {
			for i := range work {
				found[i], errs[i] = changedAfter(filepath.Join(modules, entries[i].Name()), since)
			}
		})
	}
	for i := range entries {
		work <- i
	}
	close(work)
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	for _, e := range entries {
		fmt.Fprintf(a.h, "installed %q\n", e.Name())
	}
	for _, p := range slices.Concat(found...) {
		rel, err := filepath.Rel(modules, p)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		if err := a.editedPath(p, "edited "+filepath.ToSlash(rel)); err != nil {
			return err
		}
	}
	return nil
}

func (a *ambient) editedPath(p, label string) error {
	info, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	if !info.IsDir() {
		return a.hashFile(p, label)
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	for _, e := range entries {
		fmt.Fprintf(a.h, "%s holds %q\n", label, e.Name())
	}
	return nil
}

func changedAfter(top string, since time.Time) ([]string, error) {
	var out []string
	err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(since) {
			out = append(out, p)
		}
		return nil
	})
	return out, err
}
