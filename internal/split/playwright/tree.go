package playwright

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxTreeFiles = 50_000
	maxTreeBytes = 512 << 20
)

var errTreeTooBig = errors.New("tree too big to fingerprint")

// Tree fingerprints the files a listing depends on: the step directory, every project's test directory and the config file.
// Skip names the Playwright output directories, relative to the step directory; Sum is empty when the tree was too big to hash.
type Tree struct {
	Sum   string   `json:"sum,omitempty"`
	Roots []string `json:"roots,omitempty"`
	Skip  []string `json:"skip,omitempty"`
}

// TreeOf fingerprints dir and the inputs the listing names outside it, skipping node_modules, dot directories and output directories.
func TreeOf(dir string, l Listing) (Tree, error) {
	tr := Tree{Roots: []string{"."}}
	for _, p := range l.inputs {
		if p == "" {
			continue
		}
		if rel, ok := relativeTo(dir, p); ok && !strings.HasPrefix(rel, "..") {
			continue
		} else if ok && !slices.Contains(tr.Roots, rel) {
			tr.Roots = append(tr.Roots, rel)
		}
	}
	for _, p := range l.outputs {
		if rel, ok := relativeTo(dir, p); ok && rel != "." && !strings.HasPrefix(rel, "..") && !slices.Contains(tr.Skip, rel) {
			tr.Skip = append(tr.Skip, rel)
		}
	}
	slices.Sort(tr.Roots[1:])
	slices.Sort(tr.Skip)
	sum, err := tr.sum(dir)
	if errors.Is(err, errTreeTooBig) {
		return tr, nil
	}
	tr.Sum = sum
	return tr, err
}

// Same reports whether dir still hashes to Sum; a tree with no Sum is never the same.
func (tr Tree) Same(dir string) (bool, error) {
	if tr.Sum == "" {
		return false, nil
	}
	sum, err := tr.sum(dir)
	if errors.Is(err, errTreeTooBig) {
		return false, nil
	}
	return sum == tr.Sum, err
}

func relativeTo(dir, p string) (string, bool) {
	if !filepath.IsAbs(p) {
		return filepath.ToSlash(filepath.Clean(p)), true
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(abs, p)
	if err != nil {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

type treeHash struct {
	h            hash.Hash
	files, bytes int64
	skip         map[string]bool
	omit         func(path string) bool
	dots         func(path string) bool
	link         func(path string) bool
}

func (tr Tree) sum(dir string) (string, error) {
	th := &treeHash{h: sha256.New(), skip: map[string]bool{}}
	for _, s := range tr.Skip {
		th.skip[filepath.Clean(filepath.Join(dir, filepath.FromSlash(s)))] = true
	}
	for _, r := range tr.Roots {
		fmt.Fprintf(th.h, "root %s\n", r)
		if err := th.walk(filepath.Join(dir, filepath.FromSlash(r))); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(th.h.Sum(nil)), nil
}

func (th *treeHash) walk(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == root {
				fmt.Fprintf(th.h, "missing\n")
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && path != root && (d.Name() == "node_modules" || (strings.HasPrefix(d.Name(), ".") && (th.dots == nil || !th.dots(path))) || th.skip[filepath.Clean(path)]):
			return filepath.SkipDir
		case d.IsDir():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if th.link != nil && !th.link(path) {
				return errTreeTooBig
			}
			fmt.Fprintf(th.h, "link %q %q\n", rel, target)
			return nil
		case !d.Type().IsRegular() || (th.omit != nil && th.omit(path)):
			return nil
		}
		return th.file(path, rel)
	})
}

func (th *treeHash) file(path, rel string) error {
	th.files++
	if th.files > maxTreeFiles {
		return errTreeTooBig
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	content := sha256.New()
	n, err := io.Copy(content, f)
	if err != nil {
		return err
	}
	th.bytes += n
	if th.bytes > maxTreeBytes {
		return errTreeTooBig
	}
	fmt.Fprintf(th.h, "file %q %d %x\n", rel, n, content.Sum(nil))
	return nil
}
