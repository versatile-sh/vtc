package spec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// File is one spec file: its slash-separated path relative to the folder of the step, and its size in bytes.
type File struct {
	Path string
	Size int64
}

// Shell runs a command with sh in a folder and returns what it wrote to standard output.
type Shell func(ctx context.Context, dir, command string) ([]byte, error)

// ErrNoSpecs is returned when files or list name no spec.
var ErrNoSpecs = errors.New("no spec file")

// List returns the specs of the options in dir, sorted by path, each one checked to be a path every shard can be given.
func (o Options) List(ctx context.Context, dir string, sh Shell) ([]File, error) {
	var files []File
	var err error
	if o.ListCmd != "" {
		files, err = o.listed(ctx, dir, sh)
	} else {
		var globs []glob
		if globs, err = compileAll(o.Files); err == nil {
			files, err = walk(dir, func(p string) bool { return selects(globs, p) }, mentions(o.Files, "node_modules"))
		}
	}
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: files or list selects nothing in %s (fix: check the globs against the folder of the step)", ErrNoSpecs, dir)
	}
	for _, f := range files {
		if err := o.checkPath(f.Path); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func mentions(patterns []string, word string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return !strings.HasPrefix(p, "!") && strings.Contains(p, word) })
}

func (o Options) listed(ctx context.Context, dir string, sh Shell) ([]File, error) {
	if sh == nil {
		return nil, refuse("a list command with no shell to run it", "use files: instead of list:")
	}
	raw, err := sh(ctx, dir, o.ListCmd)
	if err != nil {
		return nil, fmt.Errorf("list the specs with %q: %w (fix: run it by hand in %s; it must exit 0 and print one path per line)", o.ListCmd, err, dir)
	}
	at := folders(dir)
	var out []File
	seen := map[string]bool{}
	for line := range strings.Lines(string(raw)) {
		p := strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(p) == "" {
			continue
		}
		rel := at.relative(p)
		if seen[rel] {
			return nil, fmt.Errorf("the list command %q names %s twice (fix: print each path once, for example through sort -u)", o.ListCmd, rel)
		}
		seen[rel] = true
		if err := o.checkPath(rel); err != nil {
			return nil, err
		}
		info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("the list command %q printed %q, which is no file in %s (fix: print only paths, and any message to standard error)", o.ListCmd, p, dir)
		}
		out = append(out, File{Path: rel, Size: info.Size()})
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (o Options) checkPath(p string) error {
	bad := ""
	switch {
	case p == "" || path.IsAbs(p) || filepath.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../"):
		return refuse(fmt.Sprintf("the spec path %q leaves the folder of the step", p), "set dir: of the step to a folder that holds every spec")
	case !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl):
		bad = "a line break, a control character or bytes that are not UTF-8"
	case strings.HasPrefix(p, "-"):
		bad = "a first character the runner would read as an option"
	case o.Join == JoinComma && strings.Contains(p, ","):
		bad = "a comma, which join: comma uses between specs"
	case o.By == Cypress && strings.ContainsAny(p, "[]{}()*?!,\\"):
		bad = "one of [ ] { } ( ) * ? ! , which Cypress reads as a pattern in --spec"
	}
	if bad != "" {
		return refuse(fmt.Sprintf("the spec path %q holds %s", p, bad), "rename the file, or leave it out")
	}
	return nil
}

func walk(dir string, want func(string) bool, modules bool) ([]File, error) {
	w := walker{root: dir, want: want, modules: modules}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("list the spec files: %w", err)
	}
	if err := w.folder("", []string{real}); err != nil {
		return nil, fmt.Errorf("list the spec files: %w", err)
	}
	slices.SortFunc(w.out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return w.out, nil
}

type walker struct {
	root    string
	want    func(string) bool
	modules bool
	out     []File
}

func (w *walker) folder(rel string, above []string) error {
	entries, err := os.ReadDir(filepath.Join(w.root, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := path.Join(rel, e.Name())
		full := filepath.Join(w.root, filepath.FromSlash(p))
		linked := e.Type()&os.ModeSymlink != 0
		if !linked && !e.IsDir() && !w.want(p) {
			continue
		}
		info, err := os.Stat(full)
		if err != nil {
			if linked && !w.want(p) {
				continue
			}
			return err
		}
		switch {
		case info.Mode().IsRegular() && w.want(p):
			w.out = append(w.out, File{Path: p, Size: info.Size()})
		case info.IsDir() && !w.skipped(e.Name()):
			real, err := filepath.EvalSymlinks(full)
			if err != nil {
				return err
			}
			if slices.Contains(above, real) {
				continue
			}
			if err := w.folder(p, append(slices.Clip(above), real)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *walker) skipped(name string) bool {
	return name == ".git" || name == ".vtc" || (name == "node_modules" && !w.modules)
}

type bases []string

func folders(dir string) bases {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return bases{dir}
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil && real != abs {
		return bases{abs, real}
	}
	return bases{abs}
}

func (b bases) relative(p string) string {
	if !filepath.IsAbs(p) {
		return path.Clean(filepath.ToSlash(p))
	}
	for _, base := range b {
		if rel, err := filepath.Rel(base, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// Digest identifies a listing by its paths, so a shard can tell that it sees the specs the plan saw.
func Digest(files []File) string {
	h := sha256.New()
	for _, p := range Paths(files) {
		h.Write([]byte(p + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Paths returns the paths of files in order.
func Paths(files []File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}
