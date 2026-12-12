// Package fingerprint reads what a step's result can depend on from the disk: the files its globs match, the files that
// build the Go packages it tests, the variables it inherits and its definition, as the digests a cache key is made of.
package fingerprint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/core/cache"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/gotest"
)

// ErrUnhashable wraps every reason a step's inputs cannot be hashed: an unreadable file, a path outside the project, a file
// an isolated step would not see.
var ErrUnhashable = errors.New("cannot be hashed")

// ModuleFiles are the files of a Go module or workspace that can change every package.
var ModuleFiles = []string{"go.mod", "go.sum", "go.work", "go.work.sum"}

// Tree is the project root and, for a step isolated in a worktree of HEAD, the tracked files it will see; nil means all.
type Tree struct {
	Root    string
	Tracked map[string]bool
}

// Files returns the files under the root that globs select (only tracked ones when Tracked is set), with their digests, by path.
// A glob that reaches outside the root, a symlink that leaves it and an unreadable file are errors wrapping ErrUnhashable.
func (t Tree) Files(globs []string) ([]cache.File, error) {
	if len(globs) == 0 {
		return nil, nil
	}
	p, err := affect.Compile(globs)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnhashable, err)
	}
	var roots []string
	for _, g := range globs {
		body := strings.TrimPrefix(strings.TrimSpace(g), "./")
		if strings.HasPrefix(body, "!") {
			continue
		}
		segs := strings.Split(strings.TrimSuffix(body, "/"), "/")
		if slices.Contains(segs, "..") {
			return nil, fmt.Errorf("%w: the pattern %q reaches outside the project", ErrUnhashable, g)
		}
		i := slices.IndexFunc(segs, func(s string) bool { return strings.ContainsAny(s, "*?[") })
		if i < 0 {
			i = len(segs)
		}
		roots = append(roots, path.Join(segs[:i]...))
	}
	seen := map[string]bool{}
	var out []cache.File
	for _, r := range roots {
		err := t.walk(r, func(rel string) error {
			if seen[rel] {
				return nil
			}
			seen[rel] = true
			if ok, _ := p.Match(rel); !ok || (t.Tracked != nil && !t.Tracked[rel]) {
				return nil
			}
			f, err := t.file(rel)
			if err != nil {
				return err
			}
			out = append(out, f)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b cache.File) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

func (t Tree) walk(rel string, visit func(rel string) error) error {
	start := filepath.Join(t.Root, filepath.FromSlash(rel))
	if _, err := os.Lstat(start); errors.Is(err, iofs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(start, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUnhashable, err)
		}
		r, err := filepath.Rel(t.Root, p)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUnhashable, err)
		}
		r = filepath.ToSlash(r)
		if d.IsDir() {
			if d.Name() == ".git" || r == ".shinsoku" {
				return filepath.SkipDir
			}
			return nil
		}
		return visit(r)
	})
}

// File returns the digest of one file by its slash path under the root; a path or symlink that leaves the root, an
// untracked file when Tracked is set and an unreadable file are errors wrapping ErrUnhashable.
func (t Tree) File(rel string) (cache.File, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return cache.File{}, fmt.Errorf("%w: %s is outside the project", ErrUnhashable, rel)
	}
	if t.Tracked != nil && !t.Tracked[rel] {
		return cache.File{}, fmt.Errorf("%w: %s is not tracked", ErrUnhashable, rel)
	}
	return t.file(rel)
}

func (t Tree) file(rel string) (cache.File, error) {
	abs := filepath.Join(t.Root, filepath.FromSlash(rel))
	info, err := os.Lstat(abs)
	if err != nil {
		return cache.File{}, fmt.Errorf("%w: %w", ErrUnhashable, err)
	}
	prefix := ""
	if info.Mode()&iofs.ModeSymlink != 0 {
		link, err := os.Readlink(abs)
		if err != nil {
			return cache.File{}, fmt.Errorf("%w: %w", ErrUnhashable, err)
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return cache.File{}, fmt.Errorf("%w: %w", ErrUnhashable, err)
		}
		if !inside(t.Root, real) {
			return cache.File{}, fmt.Errorf("%w: %s links outside the project, to %s", ErrUnhashable, rel, link)
		}
		if st, err := os.Stat(real); err == nil && st.IsDir() {
			return cache.File{Path: rel, Digest: cache.Digest([]byte("symlink:" + link))}, nil
		}
		prefix = "symlink:" + link + "\n"
	}
	d, err := digestFile(abs, prefix)
	if err != nil {
		return cache.File{}, err
	}
	return cache.File{Path: rel, Digest: d}, nil
}

func inside(root, p string) bool {
	_, ok := relative(root, p)
	return ok
}

func relative(root, abs string) (string, bool) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot = root
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		real = abs
	}
	for _, r := range []string{realRoot, root} {
		for _, p := range []string{real, abs} {
			if rel, err := filepath.Rel(r, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return rel, true
			}
		}
	}
	return "", false
}

func digestFile(abs, prefix string) (string, error) {
	f, err := os.Open(abs)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnhashable, err)
	}
	defer f.Close()
	h := sha256.New()
	_, _ = io.WriteString(h, prefix)
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("%w: read %s: %w", ErrUnhashable, abs, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Go returns the files that build pkgs and their tests, every testdata folder of theirs, and the module files from dir up to
// the root; a package of a module at a version is named path@version instead, since go.sum pins its content.
func (t Tree) Go(dir string, pkgs []gotest.Package) ([]cache.File, []string, error) {
	var files []cache.File
	var modules []string
	seen := map[string]bool{}
	add := func(abs string) error {
		rel := t.name(abs)
		if seen[rel] {
			return nil
		}
		seen[rel] = true
		if t.Tracked != nil && !t.Tracked[rel] {
			return fmt.Errorf("%w: %s is not in HEAD, so the isolated worktree would not have it", ErrUnhashable, rel)
		}
		d, err := digestFile(abs, "")
		if err != nil {
			return err
		}
		files = append(files, cache.File{Path: rel, Digest: d})
		return nil
	}
	for _, p := range pkgs {
		if p.Standard || p.TestMain {
			continue
		}
		if m := versioned(p.Module); m != "" {
			if !slices.Contains(modules, m) {
				modules = append(modules, m)
			}
			continue
		}
		if p.Dir == "" {
			return nil, nil, fmt.Errorf("%w: package %s has no folder", ErrUnhashable, p.ImportPath)
		}
		for _, f := range p.Files {
			if !filepath.IsAbs(f) {
				f = filepath.Join(p.Dir, f)
			}
			if err := add(f); err != nil {
				return nil, nil, err
			}
		}
		if p.Module != nil && p.Module.GoMod != "" {
			if err := add(p.Module.GoMod); err != nil && !errors.Is(err, iofs.ErrNotExist) {
				return nil, nil, err
			}
		}
		testdata := filepath.Join(p.Dir, "testdata")
		if st, err := os.Stat(testdata); err == nil && st.IsDir() {
			err := filepath.WalkDir(testdata, func(q string, d iofs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				return add(q)
			})
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %w", ErrUnhashable, err)
			}
		}
	}
	for d := filepath.Join(t.Root, filepath.FromSlash(dir)); ; d = filepath.Dir(d) {
		for _, name := range ModuleFiles {
			if _, err := os.Stat(filepath.Join(d, name)); err == nil {
				if err := add(filepath.Join(d, name)); err != nil {
					return nil, nil, err
				}
			}
		}
		if !inside(t.Root, d) || d == filepath.Clean(t.Root) || d == filepath.Dir(d) {
			break
		}
	}
	slices.SortFunc(files, func(a, b cache.File) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(modules)
	return files, modules, nil
}

func (t Tree) name(abs string) string {
	if rel, ok := relative(t.Root, abs); ok {
		return filepath.ToSlash(rel)
	}
	return abs
}

func versioned(m *gotest.Module) string {
	switch {
	case m == nil || m.Main:
		return ""
	case m.Replace != nil && m.Replace.Version != "":
		return m.Path + "=>" + m.Replace.Path + "@" + m.Replace.Version
	case m.Replace != nil:
		return ""
	case m.Version != "":
		return m.Path + "@" + m.Version
	}
	return ""
}

// Volatile are the inherited variables that never reach a step's result, left out of every key: the terminal, the session,
// the shell's own bookkeeping and the agents of ssh and gpg.
var Volatile = []string{
	"_", "PWD", "OLDPWD", "SHLVL", "TERM", "TERM_*", "COLORTERM", "COLUMNS", "LINES", "WINDOWID", "DISPLAY", "WAYLAND_DISPLAY",
	"SSH_AUTH_SOCK", "SSH_AGENT_PID", "SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY", "GPG_AGENT_INFO", "GPG_TTY",
	"DBUS_SESSION_BUS_ADDRESS", "XDG_SESSION_*", "XDG_VTNR", "XDG_SEAT", "TMUX", "TMUX_PANE", "STY", "LS_COLORS", "LSCOLORS",
	"HISTFILE", "HISTSIZE", "HISTFILESIZE", "HISTCONTROL", "PS1", "PS2", "PS4", "PROMPT_COMMAND", "MAIL", "VTE_VERSION",
	"KITTY_*", "ALACRITTY_*", "ITERM_*", "WEZTERM_*", "KONSOLE_*", "GNOME_TERMINAL_*", "TERMINAL_EMULATOR",
}

// Inherited returns the variables of environ that are not in env (the step sets those), Volatile or ignore, as KEY=VALUE.
// The values only ever reach a hash.
func Inherited(environ []string, env map[string]string, ignore []string) []string {
	var out []string
	for _, kv := range environ {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		if _, set := env[name]; set {
			continue
		}
		if slices.ContainsFunc(slices.Concat(Volatile, ignore), func(p string) bool {
			m, err := path.Match(p, name)
			return err == nil && m
		}) {
			continue
		}
		out = append(out, kv)
	}
	slices.Sort(out)
	return out
}

var toolchain = []string{"GO*", "CGO_*", "CC", "CXX", "FC", "AR", "PKG_CONFIG*", "PATH", "LD_*", "DYLD_*", "SDKROOT", "MACOSX_DEPLOYMENT_TARGET"}

// Toolchain returns the variables of environ that the go command and its C toolchain read, as KEY=VALUE, less the ones
// the step sets or ignore names. The variables a test reads are keyed per package, not here.
func Toolchain(environ []string, env map[string]string, ignore []string) []string {
	var out []string
	for _, kv := range Inherited(environ, env, ignore) {
		name, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(toolchain, func(p string) bool {
			m, err := path.Match(p, name)
			return err == nil && m
		}) {
			out = append(out, kv)
		}
	}
	return out
}

type definition struct {
	ID      string            `json:"id"`
	Run     []string          `json:"run"`
	Dir     string            `json:"dir"`
	Env     map[string]string `json:"env"`
	Needs   []string          `json:"needs"`
	Locks   []string          `json:"locks"`
	Timeout int64             `json:"timeout_ns"`
	Isolate string            `json:"isolate"`
	Inputs  []string          `json:"inputs"`
	Select  *port.Select      `json:"select"`
	Split   *port.Split       `json:"split"`
}

// Definition is the digest of a step as the configuration defines it, before it is split or narrowed.
func Definition(s port.Step) string {
	data, err := json.Marshal(definition{
		ID: s.ID, Run: s.Run, Dir: s.Dir, Env: s.Env, Needs: s.Needs, Locks: s.Locks, Timeout: int64(s.Timeout),
		Isolate: s.Isolate, Inputs: s.Inputs, Select: s.Select, Split: s.Split,
	})
	if err != nil {
		return ""
	}
	return cache.Digest(data)
}
