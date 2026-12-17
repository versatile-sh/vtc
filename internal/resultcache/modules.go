package resultcache

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

var stateFolders = []string{".git", ".hg", ".svn", ".jj", ".vtc"}

var moduleCaches = []string{".cache", ".vite", ".vite-temp", ".vitest"}

type moduleFile struct {
	path, stamp, target string
	at                  string
}

// Modules digests the content of every package installed anywhere in the checkout that holds root, without the folders tools cache in; memo
// keeps the digest of an unchanged installation, by the size, times and inode of its files.
func Modules(root, memo string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	_, top := ancestry(abs)
	folders, err := moduleFolders(top)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	var files []moduleFile
	for _, folder := range folders {
		found, err := moduleFiles(folder)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		rel, err := filepath.Rel(top, folder)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		for j := range found {
			found[j].path = filepath.ToSlash(rel) + "/" + found[j].path
		}
		files = append(files, found...)
	}
	stamps := sha256.New()
	stamped := true
	for _, f := range files {
		stamped = stamped && (f.stamp != "" || f.target != "")
		fmt.Fprintf(stamps, "%q %s %q\n", f.path, f.stamp, f.target)
	}
	known := filepath.Join(memo, hex.EncodeToString(stamps.Sum(nil)))
	if raw, err := os.ReadFile(filepath.Clean(known)); stamped && err == nil && len(raw) == 2*sha256.Size {
		return string(raw), nil
	}
	sum, err := moduleContent(files)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	if stamped {
		remember(memo, known, sum)
	}
	return sum, nil
}

func moduleFolders(top string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case path == top:
			return nil
		case d.Name() == "node_modules":
			out = append(out, path)
		case !d.IsDir() || !slices.Contains(stateFolders, d.Name()):
			return nil
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	return out, err
}

func remember(memo, path, sum string) {
	if os.RemoveAll(memo) == nil && os.MkdirAll(memo, 0o750) == nil {
		_ = os.WriteFile(path, []byte(sum), 0o600)
	}
}

func moduleFiles(top string) ([]moduleFile, error) {
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		out   []moduleFile
		first error
		slots = make(chan struct{}, 2*runtime.GOMAXPROCS(0))
	)
	var visit func(dir string)
	visit = func(dir string) {
		defer wg.Done()
		slots <- struct{}{}
		entries, err := os.ReadDir(dir)
		var found []moduleFile
		var below []string
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			if e.IsDir() {
				if filepath.Base(dir) != "node_modules" || !slices.Contains(moduleCaches, e.Name()) {
					below = append(below, p)
				}
				continue
			}
			f, ferr := moduleFileOf(top, p, e)
			err = cmp.Or(err, ferr)
			found = append(found, f)
		}
		<-slots
		mu.Lock()
		out = append(out, found...)
		if err != nil && first == nil && !(dir == top && errors.Is(err, fs.ErrNotExist)) {
			first = err
		}
		mu.Unlock()
		for _, p := range below {
			wg.Add(1)
			go visit(p)
		}
	}
	wg.Add(1)
	visit(top)
	wg.Wait()
	slices.SortFunc(out, func(a, b moduleFile) int { return strings.Compare(a.path, b.path) })
	return out, first
}

func moduleFileOf(top, p string, e fs.DirEntry) (moduleFile, error) {
	rel, err := filepath.Rel(top, p)
	if err != nil {
		return moduleFile{}, err
	}
	f := moduleFile{path: filepath.ToSlash(rel), at: p}
	if isLink(e.Type()) {
		f.target, err = os.Readlink(p)
		return f, err
	}
	info, err := e.Info()
	if err != nil {
		return f, err
	}
	f.stamp = stampOf(info)
	return f, nil
}

func moduleContent(files []moduleFile) (string, error) {
	sums := make([]string, len(files))
	errs := make([]error, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				sums[i], errs[i] = contentOf(files[i])
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	h := sha256.New()
	for i, f := range files {
		fmt.Fprintf(h, "%q %s\n", f.path, sums[i])
	}
	return hex.EncodeToString(h.Sum(nil)), errors.Join(errs...)
}

func contentOf(f moduleFile) (string, error) {
	if f.target != "" {
		return "link " + f.target, nil
	}
	r, err := os.Open(filepath.Clean(f.at))
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, r)
	return fmt.Sprintf("%d %x", n, h.Sum(nil)), err
}
