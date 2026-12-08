// Package prune writes the smallest part of a repository that named Go tasks need to build or test, for a container
// build whose module layer is cached apart from the sources.
package prune

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/golist"
)

// ErrInvalid reports options that cannot produce a pruned tree; the message names the fix.
var ErrInvalid = errors.New("invalid prune")

// Task is one task to prune for: its directory relative to the root, its package patterns and whether it tests them.
type Task struct {
	ID       string
	Dir      string
	Packages []string
	Test     bool
}

// Options says what to prune; Inputs selects extra files, minus those Ignored returns (git check-ignore), outside the
// directories Skip names (.git, the state directory). Docker splits Out into deps and full.
type Options struct {
	Root        string
	Out         string
	Tasks       []Task
	ConfigFiles []string
	Inputs      func(rel string) bool
	Ignored     func(rels []string) ([]string, error)
	Skip        []string
	Docker      bool
}

// Result is what was written: every file of the pruned tree, the module files among them and the local Go packages.
type Result struct {
	Files    []string
	Deps     []string
	Packages []string
}

// DepsDir and FullDir are the two folders --docker writes: the module files alone, and the whole pruned tree.
const (
	DepsDir = "deps"
	FullDir = "full"
)

var moduleNames = []string{"go.mod", "go.sum", "go.work", "go.work.sum"}

type collector struct {
	root  string
	src   *os.Root
	files map[string]bool
	trees map[string]bool
	pkgs  map[string]bool
}

// Prune lists the closure of every task with the go tool through r, collects the files it needs and writes them under Out.
func Prune(ctx context.Context, r golist.Runner, o Options) (Result, error) {
	if err := check(o); err != nil {
		return Result{}, err
	}
	src, err := os.OpenRoot(o.Root)
	if err != nil {
		return Result{}, err
	}
	defer src.Close()
	c := &collector{root: o.Root, src: src, files: map[string]bool{}, trees: map[string]bool{}, pkgs: map[string]bool{}}
	for _, t := range o.Tasks {
		if err := c.task(ctx, r, t); err != nil {
			return Result{}, fmt.Errorf("task %q: %w", t.ID, err)
		}
	}
	for _, f := range o.ConfigFiles {
		c.addIfExists(f)
	}
	if err := c.walkTrees(); err != nil {
		return Result{}, err
	}
	if o.Inputs != nil {
		if err := c.inputs(o); err != nil {
			return Result{}, err
		}
	}
	res := Result{Files: slices.Sorted(maps.Keys(c.files)), Packages: slices.Sorted(maps.Keys(c.pkgs))}
	for _, f := range res.Files {
		if slices.Contains(moduleNames, path.Base(f)) && !inVendor(f) {
			res.Deps = append(res.Deps, f)
		}
	}
	if err := os.Mkdir(o.Out, 0o750); err != nil && !errors.Is(err, iofs.ErrExist) {
		return Result{}, err
	}
	if !o.Docker {
		return res, write(src, o.Out, res.Files)
	}
	if err := write(src, filepath.Join(o.Out, DepsDir), res.Deps); err != nil {
		return Result{}, err
	}
	return res, write(src, filepath.Join(o.Out, FullDir), res.Files)
}

func check(o Options) error {
	switch {
	case !filepath.IsAbs(o.Root) || !filepath.IsAbs(o.Out):
		return fmt.Errorf("%w: root %q and out %q must be absolute paths", ErrInvalid, o.Root, o.Out)
	case len(o.Tasks) == 0:
		return fmt.Errorf("%w: no task to prune for (fix: name at least one task)", ErrInvalid)
	}
	entries, err := os.ReadDir(o.Out)
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%w: %s is not empty (fix: remove it or pick another --out)", ErrInvalid, o.Out)
	}
	for _, t := range o.Tasks {
		if len(t.Packages) == 0 {
			return fmt.Errorf("%w: task %q covers no Go package (fix: give it package patterns)", ErrInvalid, t.ID)
		}
	}
	return nil
}

func inVendor(rel string) bool {
	return rel == "vendor" || strings.HasPrefix(rel, "vendor/") || strings.Contains(rel, "/vendor/")
}

func (c *collector) rel(abs string) (string, error) {
	rel, err := filepath.Rel(c.root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s is outside the root %s (fix: prune from the directory that holds every module the tasks use)", ErrInvalid, abs, c.root)
	}
	return filepath.ToSlash(rel), nil
}

func (c *collector) addIfExists(rel string) {
	if info, err := c.src.Stat(filepath.FromSlash(rel)); err == nil && info.Mode().IsRegular() {
		c.files[rel] = true
	}
}

func (c *collector) moduleDir(abs string) error {
	rel, err := c.rel(abs)
	if err != nil {
		return err
	}
	c.addIfExists(path.Join(rel, "go.mod"))
	c.addIfExists(path.Join(rel, "go.sum"))
	return nil
}

func (c *collector) task(ctx context.Context, r golist.Runner, t Task) error {
	dir := filepath.Join(c.root, filepath.FromSlash(t.Dir))
	env, err := golist.Env(ctx, r, dir, "GOMOD", "GOWORK")
	if err != nil {
		return err
	}
	gomod, gowork := env[0], env[1]
	if gomod == "" || gomod == os.DevNull {
		return fmt.Errorf("%w: %s is in no Go module (fix: point the task at a module directory)", ErrInvalid, dir)
	}
	mods := []string{gomod}
	if gowork != "" && gowork != "off" {
		if mods, err = c.workspace(ctx, r, dir, gowork); err != nil {
			return err
		}
	}
	for _, m := range mods {
		if err := c.module(ctx, r, dir, m); err != nil {
			return err
		}
	}
	args := []string{"-deps"}
	if t.Test {
		args = append(args, "-test")
	}
	pkgs, err := golist.List(ctx, r, dir, append(args, t.Packages...)...)
	if err != nil {
		return err
	}
	for _, p := range pkgs {
		if err := c.pkg(p, t.Test); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) workspace(ctx context.Context, r golist.Runner, dir, gowork string) ([]string, error) {
	rel, err := c.rel(gowork)
	if err != nil {
		return nil, err
	}
	c.addIfExists(rel)
	c.addIfExists(rel + ".sum")
	w, err := golist.ReadGoWork(ctx, r, dir, gowork)
	if err != nil {
		return nil, err
	}
	base := filepath.Dir(gowork)
	var mods []string
	for _, u := range w.Use {
		mods = append(mods, filepath.Join(abs(base, u.DiskPath), "go.mod"))
	}
	if err := c.replaces(base, w.Replace); err != nil {
		return nil, err
	}
	c.vendor(base)
	return mods, nil
}

func (c *collector) module(ctx context.Context, r golist.Runner, dir, gomod string) error {
	base := filepath.Dir(gomod)
	if err := c.moduleDir(base); err != nil {
		return err
	}
	m, err := golist.ReadGoMod(ctx, r, dir, gomod)
	if err != nil {
		return err
	}
	c.vendor(base)
	return c.replaces(base, m.Replace)
}

func (c *collector) replaces(base string, reps []golist.Replace) error {
	for _, rep := range reps {
		if rep.New.Version != "" {
			continue
		}
		if err := c.moduleDir(abs(base, rep.New.Path)); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) vendor(base string) {
	rel, err := c.rel(filepath.Join(base, "vendor"))
	if err != nil {
		return
	}
	if info, err := c.src.Stat(filepath.FromSlash(rel)); err == nil && info.IsDir() {
		c.trees[rel] = true
	}
}

func abs(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, filepath.FromSlash(p))
}

func (c *collector) pkg(p golist.Package, test bool) error {
	if p.Standard || !p.Module.Local() || p.Dir == "" || strings.HasSuffix(golist.Bare(p.ImportPath), ".test") {
		return nil
	}
	rel, err := c.rel(p.Dir)
	if err != nil {
		return err
	}
	c.pkgs[golist.Bare(p.ImportPath)] = true
	files := p.BuildFiles()
	if test && !p.DepOnly {
		files = append(files, p.TestFiles()...)
		if info, err := c.src.Stat(filepath.FromSlash(path.Join(rel, "testdata"))); err == nil && info.IsDir() {
			c.trees[path.Join(rel, "testdata")] = true
		}
	}
	for _, f := range files {
		if filepath.IsAbs(f) {
			continue
		}
		c.files[path.Join(rel, filepath.ToSlash(f))] = true
	}
	return nil
}

func (c *collector) walkTrees() error {
	for _, tree := range slices.Sorted(maps.Keys(c.trees)) {
		err := iofs.WalkDir(c.src.FS(), tree, func(p string, d iofs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				c.files[p] = true
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) inputs(o Options) error {
	out, err := filepath.Rel(o.Root, o.Out)
	if err != nil {
		return err
	}
	out = filepath.ToSlash(out)
	var found []string
	err = iofs.WalkDir(c.src.FS(), ".", func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (p == out || slices.Contains(o.Skip, p) || slices.Contains(o.Skip, d.Name())) {
				return iofs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && o.Inputs(p) {
			found = append(found, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	var ignored []string
	if o.Ignored != nil {
		if ignored, err = o.Ignored(found); err != nil {
			return err
		}
	}
	for _, p := range found {
		if !slices.Contains(ignored, p) {
			c.files[p] = true
		}
	}
	return nil
}

func write(src *os.Root, out string, files []string) error {
	if err := os.Mkdir(out, 0o750); err != nil && !errors.Is(err, iofs.ErrExist) {
		return err
	}
	dst, err := os.OpenRoot(out)
	if err != nil {
		return err
	}
	defer dst.Close()
	for _, f := range files {
		if err := copyFile(src, dst, filepath.FromSlash(f)); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst *os.Root, rel string) error {
	in, err := src.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := dst.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	w, err := dst.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, in); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}
