// Package resultcache replays the result of a JavaScript test file whose inputs did not change: a content key per file,
// an on-disk store of passing files only, and the merge of replayed files into the tool's JSON report.
package resultcache

import (
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/shinsoku/core/cache"
	"github.com/versatile-sh/shinsoku/fingerprint"
)

// Tool is the test runner whose files a key, an entry or a report belongs to.
type Tool string

// The supported tools.
const (
	Jest       Tool = "jest"
	Playwright Tool = "playwright"
)

const formatVersion = 1

// ErrUncacheable wraps every reason a file gets no key or an entry is not stored; the caller then runs the file.
var ErrUncacheable = errors.New("not cacheable")

// Facts are the run-wide inputs of a key: Config digests the config and every file it names (setup, transforms, mocks);
// Args keeps run-shaping arguments (-t, --grep) and drops file lists, shards and reporters. Env values never reach an entry.
type Facts struct {
	Tool     Tool              `json:"tool"`
	Version  string            `json:"version"`
	Config   string            `json:"config"`
	Lockfile string            `json:"lockfile"`
	Runtime  string            `json:"runtime"`
	Browsers map[string]string `json:"browsers"`
	Env      map[string]string `json:"env"`
	Args     []string          `json:"args"`
}

// Inputs are the files a test file imports, transitively; Complete is false when the graph met an opaque or unresolved import.
type Inputs struct {
	Files    []string
	Complete bool
}

// Bypass names why runs with these facts must never use the cache (snapshot writes, coverage, watch, retries), or is empty.
func Bypass(f Facts) string {
	switch f.Tool {
	case Jest:
		return jestBypass(f.Args, f.Env)
	case Playwright:
		return playwrightBypass(f.Args)
	}
	return fmt.Sprintf("unknown tool %q", f.Tool)
}

type flag struct {
	name, value string
	valued      bool
}

func flags(args []string, takesValue map[string]bool) []flag {
	var out []flag
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, value, valued := strings.Cut(a, "=")
		if !valued && takesValue[name] && i+1 < len(args) {
			i++
			value, valued = args[i], true
		}
		out = append(out, flag{name, value, valued})
	}
	return out
}

func falsy(v string) bool { return v == "false" || v == "0" }

func jestBypass(args []string, env map[string]string) string {
	ci := env["CI"] != "" && !falsy(env["CI"])
	for _, f := range flags(args, nil) {
		switch f.name {
		case "-u", "--updateSnapshot", "--update-snapshot":
			return "the run writes snapshots"
		case "--coverage", "--collectCoverage", "--collect-coverage":
			if !f.valued || !falsy(f.value) {
				return "the run collects coverage"
			}
		case "--watch", "--watchAll", "--watch-all":
			return "the run watches"
		case "--listTests", "--list-tests", "--showConfig", "--show-config":
			return "the run lists instead of testing"
		case "--no-ci":
			ci = false
		case "--ci":
			ci = !f.valued || !falsy(f.value)
		default:
			if !strings.HasPrefix(f.name, "--") && strings.Contains(f.name, "u") {
				return "the run writes snapshots"
			}
		}
	}
	if !ci {
		return "the run is not in CI mode, so Jest may write new snapshots"
	}
	return ""
}

func playwrightBypass(args []string) string {
	valued := map[string]bool{"--retries": true, "--repeat-each": true, "--update-snapshots": true}
	for _, f := range flags(args, valued) {
		switch f.name {
		case "-u", "--update-snapshots", "--update-source-method":
			if f.name != "--update-snapshots" || f.value != "none" {
				return "the run writes snapshots"
			}
		case "--retries":
			if f.value != "0" {
				return "the run retries"
			}
		case "--repeat-each":
			if f.value != "1" {
				return "the run repeats tests"
			}
		case "--last-failed", "--only-changed":
			return "the run selects by history"
		case "--ui", "--debug", "--list":
			return "the run is interactive or lists instead of testing"
		}
	}
	return ""
}

// Keyer makes the keys of one run: it checks the facts once and digests each file at most once.
type Keyer struct {
	tree  fingerprint.Tree
	tool  Tool
	facts string

	mu      sync.Mutex
	digests map[string]digest
}

type digest struct {
	file cache.File
	err  error
}

// NewKeyer checks the facts of a run under root; it fails with ErrUncacheable when a fact is missing or Bypass objects.
func NewKeyer(root string, f Facts) (*Keyer, error) {
	if reason := Bypass(f); reason != "" {
		return nil, fmt.Errorf("%w: %s", ErrUncacheable, reason)
	}
	if f.Version == "" || f.Config == "" || f.Lockfile == "" || f.Runtime == "" {
		return nil, fmt.Errorf("%w: the tool version, config, lockfile and runtime are all needed", ErrUncacheable)
	}
	if f.Tool == Playwright && len(f.Browsers) == 0 {
		return nil, fmt.Errorf("%w: the browser versions are needed", ErrUncacheable)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	return &Keyer{tree: fingerprint.Tree{Root: abs}, tool: f.Tool, facts: cache.Digest(data), digests: map[string]digest{}}, nil
}

// Key is the hex SHA-256 of the facts and the content of file, its inputs and its default-location snapshots, by relative
// path; concurrent-safe. Incomplete inputs or a file missing, unreadable or outside the root fail with ErrUncacheable.
func (k *Keyer) Key(file string, in Inputs) (string, error) {
	if !in.Complete {
		return "", fmt.Errorf("%w: the imports of %s are not fully resolved", ErrUncacheable, file)
	}
	self, err := k.digest(file)
	if err != nil {
		return "", err
	}
	snapshots, err := k.snapshots(self.Path)
	if err != nil {
		return "", err
	}
	inputs := make([]cache.File, 0, len(in.Files)+len(snapshots))
	for _, p := range slices.Concat(in.Files, snapshots) {
		d, err := k.digest(p)
		if err != nil {
			return "", err
		}
		if d.Path != self.Path {
			inputs = append(inputs, d)
		}
	}
	slices.SortFunc(inputs, func(a, b cache.File) int { return strings.Compare(a.Path, b.Path) })
	inputs = slices.CompactFunc(inputs, func(a, b cache.File) bool { return a.Path == b.Path })
	data, err := json.Marshal(struct {
		Version int          `json:"version"`
		Facts   string       `json:"facts"`
		File    cache.File   `json:"file"`
		Inputs  []cache.File `json:"inputs"`
	}{formatVersion, k.facts, self, inputs})
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	return cache.Digest(data), nil
}

func (k *Keyer) digest(p string) (cache.File, error) {
	rel, err := relative(k.tree.Root, p)
	if err != nil {
		return cache.File{}, err
	}
	k.mu.Lock()
	d, ok := k.digests[rel]
	k.mu.Unlock()
	if ok {
		return d.file, d.err
	}
	f, err := k.tree.File(rel)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrUncacheable, err)
	}
	k.mu.Lock()
	k.digests[rel] = digest{f, err}
	k.mu.Unlock()
	return f, err
}

func (k *Keyer) snapshots(rel string) ([]string, error) {
	switch k.tool {
	case Jest:
		snap := path.Join(path.Dir(rel), "__snapshots__", path.Base(rel)+".snap")
		if _, err := os.Lstat(filepath.Join(k.tree.Root, filepath.FromSlash(snap))); err != nil {
			if errors.Is(err, iofs.ErrNotExist) {
				return nil, nil
			}
			return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		return []string{snap}, nil
	case Playwright:
		dir := rel + "-snapshots"
		var out []string
		err := iofs.WalkDir(os.DirFS(k.tree.Root), dir, func(p string, d iofs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				out = append(out, p)
			}
			return nil
		})
		if err != nil && !errors.Is(err, iofs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		return out, nil
	}
	return nil, nil
}

func relative(root, p string) (string, error) {
	rel := filepath.Clean(p)
	if filepath.IsAbs(rel) {
		r, err := filepath.Rel(root, rel)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrUncacheable, err)
		}
		rel = r
	}
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%w: %s is outside the project", ErrUncacheable, p)
	}
	return filepath.ToSlash(rel), nil
}
