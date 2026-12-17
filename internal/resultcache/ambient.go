package resultcache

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

const maxAmbientFiles = 50_000

var (
	installState = []string{".package-lock.json", ".yarn-integrity", ".modules.yaml", ".pnpm-workspace-state.json"}
	patchDirs    = []string{"patches", ".yarn/patches"}
)

// Ambient digests what a test run reads without importing it, from root up to the checkout top: the install record, what changed in
// node_modules after it, patches, .env files and linked packages. A link leaving the checkout, or over 50000 files, is ErrUncacheable.
func Ambient(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	dirs, top := ancestry(abs)
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	a := &ambient{h: sha256.New(), top: realTop, seen: map[string]bool{}}
	for _, d := range dirs {
		if err := a.dir(d); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(a.h.Sum(nil)), nil
}

func ancestry(abs string) ([]string, string) {
	var dirs []string
	for d := abs; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return dirs, d
		}
		if filepath.Dir(d) == d {
			return dirs[:1], abs
		}
	}
}

type ambient struct {
	h     hash.Hash
	top   string
	files int
	seen  map[string]bool
}

func (a *ambient) dir(d string) error {
	for _, name := range installState {
		if err := a.file(filepath.Join(d, "node_modules", name), "install "+name); err != nil {
			return err
		}
	}
	for _, p := range patchDirs {
		if err := a.tree(filepath.Join(d, filepath.FromSlash(p)), "patch "+p); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(d)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".env") && !e.IsDir() {
			if err := a.file(filepath.Join(d, e.Name()), "env "+e.Name()); err != nil {
				return err
			}
		}
	}
	if err := a.edited(filepath.Join(d, "node_modules")); err != nil {
		return err
	}
	return a.links(filepath.Join(d, "node_modules"))
}

func (a *ambient) links(modules string) error {
	entries, err := os.ReadDir(modules)
	if err != nil {
		return absent(err)
	}
	for _, e := range entries {
		p := filepath.Join(modules, e.Name())
		if strings.HasPrefix(e.Name(), "@") && e.IsDir() {
			if err := a.links(p); err != nil {
				return err
			}
			continue
		}
		if !isLink(e.Type()) {
			continue
		}
		if err := a.link(p, e.Name(), e.Type()&fs.ModeSymlink == 0); err != nil {
			return err
		}
	}
	return nil
}

func (a *ambient) link(p, name string, junction bool) error {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		if junction {
			return fmt.Errorf("%w: %s is a junction that does not resolve: %w", ErrUncacheable, p, err)
		}
		if absent(err) == nil {
			fmt.Fprintf(a.h, "dangling %q\n", name)
		}
		return absent(err)
	}
	if slices.Contains(strings.Split(filepath.ToSlash(target), "/"), "node_modules") || a.seen[target] {
		return nil
	}
	if !within(a.top, target) {
		return fmt.Errorf("%w: %s links to %s, outside the checkout", ErrUncacheable, p, target)
	}
	a.seen[target] = true
	return a.tree(target, "workspace "+name)
}

func absent(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUncacheable, err)
}

func within(top, p string) bool {
	rel, err := filepath.Rel(top, p)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func (a *ambient) file(p, label string) error {
	info, err := os.Stat(p)
	if err != nil {
		return absent(err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return a.hashFile(p, label)
}

func (a *ambient) hashFile(p, label string) error {
	if a.files++; a.files > maxAmbientFiles {
		return fmt.Errorf("%w: too many files to digest beside the imports", ErrUncacheable)
	}
	f, err := os.Open(filepath.Clean(p))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	defer func() { _ = f.Close() }()
	sum := sha256.New()
	n, err := io.Copy(sum, f)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	fmt.Fprintf(a.h, "%s %d %x\n", label, n, sum.Sum(nil))
	return nil
}

func (a *ambient) tree(dir, label string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return absent(err)
	}
	if !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		switch {
		case d.IsDir() && p != dir && (d.Name() == "node_modules" || d.Name() == ".git"):
			return filepath.SkipDir
		case d.IsDir():
			return nil
		case isLink(d.Type()) && d.Type()&fs.ModeSymlink == 0:
			return fmt.Errorf("%w: %s is neither a file, a directory nor a symlink", ErrUncacheable, p)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrUncacheable, err)
			}
			rel, _ := filepath.Rel(dir, p)
			fmt.Fprintf(a.h, "%s link %q %q\n", label, filepath.ToSlash(rel), link)
			return nil
		case !d.Type().IsRegular():
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		return a.hashFile(p, label+" "+filepath.ToSlash(rel))
	})
}

func isLink(mode fs.FileMode) bool {
	return mode&(fs.ModeSymlink|fs.ModeIrregular) != 0
}
