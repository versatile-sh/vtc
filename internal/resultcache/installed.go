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

// EditedPackage names a file of the node_modules folders a project at root resolves from that is newer than the record of the install, such
// as one edited by hand, or a folder with no record; "" when every installed file is as the install left it.
func EditedPackage(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	dirs, _ := ancestry(abs)
	for _, d := range dirs {
		modules := filepath.Join(d, "node_modules")
		found, err := newerThanInstall(modules)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if len(found) > 0 {
			rel, err := filepath.Rel(abs, found[0])
			return filepath.ToSlash(rel), err
		}
	}
	return "", nil
}

func installedEntries(modules string) ([]fs.DirEntry, error) {
	entries, err := os.ReadDir(modules)
	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		return !e.IsDir() && e.Type()&fs.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") && !slices.Contains(packageStores, e.Name())
	}), err
}

func newerThanInstall(modules string) ([]string, error) {
	entries, err := installedEntries(modules)
	if err != nil {
		return nil, err
	}
	since := installedAt(modules)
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
	return slices.Concat(found...), errors.Join(errs...)
}

func (a *ambient) edited(modules string) error {
	entries, err := installedEntries(modules)
	if err != nil {
		return absent(err)
	}
	found, err := newerThanInstall(modules)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	for _, e := range entries {
		fmt.Fprintf(a.h, "installed %q\n", e.Name())
	}
	for _, p := range found {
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
