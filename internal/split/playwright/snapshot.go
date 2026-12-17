package playwright

import (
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

// Files is the state of a checkout: the digest of every file by its slash path from the checkout top, and the target of every link.
type Files struct {
	top  string
	sums map[string]string
}

var alwaysApart = []string{".git", ".hg", ".svn", ".jj", stateDirName, "node_modules"}

// Snapshot digests every file of the checkout holding dir but installed packages, version control and vtc's records, dot folders included.
// It fails when the checkout is too big, or when a link leaves it, so that a result never rests on files nobody looked at.
func Snapshot(dir string) (Files, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Files{}, err
	}
	top, ok := checkoutTop(abs)
	if !ok {
		return Files{}, errNoCheckout
	}
	real, err := filepath.EvalSymlinks(top)
	if err != nil {
		return Files{}, err
	}
	type entry struct {
		path, rel string
		runs      bool
	}
	var files []entry
	var bytes int64
	out := Files{top: top, sums: map[string]string{}}
	err = filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(top, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case path != top && slices.Contains(alwaysApart, d.Name()):
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		case d.IsDir():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			if out.sums[rel], err = linkOf(real, path); err != nil {
				return err
			}
			return nil
		case !d.Type().IsRegular():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		bytes += info.Size()
		if files = append(files, entry{path, rel, info.Mode()&0o111 != 0}); len(files) > maxTreeFiles || bytes > maxTreeBytes {
			return errTreeTooBig
		}
		return nil
	})
	if err != nil {
		return Files{}, err
	}
	sums := make([]string, len(files))
	errs := make([]error, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(files)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				sums[i], errs[i] = sumOf(files[i].path)
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	for i, f := range files {
		if f.runs {
			sums[i] += " executable"
		}
		out.sums[f.rel] = sums[i]
	}
	return out, errors.Join(errs...)
}

func checkoutTop(abs string) (string, bool) {
	for d := abs; ; d = filepath.Dir(d) {
		if info, err := os.Lstat(filepath.Join(d, ".git")); err == nil && !submodule(filepath.Join(d, ".git"), info) {
			return d, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}

func submodule(path string, info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	text, err := os.ReadFile(filepath.Clean(path))
	return err == nil && strings.Contains(filepath.ToSlash(string(text)), "/modules/")
}

func linkOf(top, path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	if end, err := filepath.EvalSymlinks(path); err == nil {
		if rel, err := filepath.Rel(top, end); err != nil || rel != "." && !filepath.IsLocal(rel) {
			return "", errTreeTooBig
		}
	}
	return "link " + target, nil
}

func sumOf(path string) (string, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

func (f Files) within(dir, p string) string {
	if !filepath.IsAbs(p) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return p
		}
		p = filepath.Join(abs, filepath.FromSlash(p))
	}
	rel, err := filepath.Rel(f.top, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(rel)
}

// Changed names, sorted, the files whose state differs between f and later, from the checkout top, but those below the skipped folders, which are
// relative to dir.
func (f Files) Changed(later Files, dir string, skip []string) []string {
	apart := f.folders(dir, skip)
	var out []string
	for p, sum := range later.sums {
		if f.sums[p] != sum && !apart(p) {
			out = append(out, p)
		}
	}
	for p := range f.sums {
		if _, ok := later.sums[p]; !ok && !apart(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func (f Files) folders(dir string, names []string) func(string) bool {
	set := make([]string, len(names))
	for i, s := range names {
		set[i] = f.within(dir, s)
	}
	return func(p string) bool {
		return slices.ContainsFunc(set, func(s string) bool { return s == "." || p == s || strings.HasPrefix(p, s+"/") })
	}
}

// World digests f without the skipped folders, the files the run itself writes (from the checkout top) and, inside the test directories, the keyed
// files, whose content is in the key of each spec that imports them; paths are relative to dir.
func (f Files) World(dir string, roots CacheRoots, skip, keyed, written []string) string {
	apart, tests := f.folders(dir, skip), f.folders(dir, roots.TestDirs)
	covered := map[string]bool{}
	for _, k := range keyed {
		covered[f.within(dir, k)] = true
	}
	made := make(map[string]bool, len(written))
	for _, w := range written {
		made[w] = true
	}
	names := make([]string, 0, len(f.sums))
	for p := range f.sums {
		if !apart(p) && !made[p] && !(covered[p] && tests(p)) {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	h := sha256.New()
	for _, p := range names {
		fmt.Fprintf(h, "%q %s\n", p, f.sums[p])
	}
	return hex.EncodeToString(h.Sum(nil))
}
