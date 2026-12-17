package jest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const packagesSchema = 1

var (
	packageReads = regexp.MustCompile("[\"'`](?:node:)?(?:fs|fs/promises|child_process|worker_threads)[\"'`]" +
		"|(?:\\brequire\\w*\\(\\s*|\\bfrom\\s*|\\bimport\\s*\\(?\\s*)[\"'`](?:node:)?(?:module|vm|cluster|inspector)[\"'`]" +
		"|\\b(?:getBuiltinModule|_linkedBinding|dlopen)\\b|\\bprocess\\.binding\\(\\s*(?:[\"'`](?:fs|spawn_sync|process_wrap|natives|contextify)|[^\"'`\\s])")
	loaders       = []string{"proxyquire", "rewire", "import-fresh", "mock-require", "require-all", "esmock", "jiti", "tsx", "ts-node"}
	runnerPackage = []string{
		"jest", "jest-circus", "jest-environment-jsdom", "jest-environment-node", "jest-jasmine2", "jest-runner", "babel-jest", "ts-jest", "@swc/jest", "expect", "@testing-library/dom",
	}
)

type packageFacts struct {
	Stamp string   `json:"stamp"`
	Reads bool     `json:"reads"`
	Needs []string `json:"needs"`
}

// Packages tells which installed packages may read files or start processes on their own, by the text of the package and of every
// package it depends on. What it learns of a package is kept under the cache folder.
type Packages struct {
	path  string
	known map[string]packageFacts
	next  map[string]packageFacts
	seen  map[string]string
}

// OpenPackages reads what is kept of the packages of the project at root in the folder dir; an empty dir keeps nothing.
func OpenPackages(root, dir string) *Packages {
	p := &Packages{next: map[string]packageFacts{}, seen: map[string]string{}}
	if dir == "" {
		return p
	}
	sum := sha256.Sum256([]byte(root))
	p.path = filepath.Join(dir, "jspackages", hex.EncodeToString(sum[:12])+".json")
	var kept struct {
		Schema   int                     `json:"schema"`
		Packages map[string]packageFacts `json:"packages"`
	}
	if raw, err := os.ReadFile(p.path); err == nil && json.Unmarshal(raw, &kept) == nil && kept.Schema == packagesSchema {
		p.known = kept.Packages
	}
	return p
}

// Save keeps what was learned for the next run.
func (p *Packages) Save() error {
	if p.path == "" || len(p.next) == 0 {
		return nil
	}
	all := maps.Clone(p.known)
	if all == nil {
		all = map[string]packageFacts{}
	}
	maps.Copy(all, p.next)
	raw, err := json.Marshal(map[string]any{"schema": packagesSchema, "packages": all})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d", p.path, os.Getpid())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.path)
}

// Reader names the package that may read files on its own when a module in the folder from imports the package name: that package or one
// it depends on, or "" when none does. A package that is not installed counts as one that reads.
func (p *Packages) Reader(from, name string) string {
	if runnerOwn(name) {
		return ""
	}
	dir, ok := installedIn(from, name)
	if !ok {
		return name
	}
	if by, ok := p.seen[dir]; ok {
		return by
	}
	p.seen[dir] = p.search(dir, name)
	return p.seen[dir]
}

func runnerOwn(name string) bool {
	return slices.Contains(runnerPackage, name) || strings.HasPrefix(name, "@jest/") || strings.HasPrefix(name, "@types/")
}

func (p *Packages) search(dir, name string) string {
	type at struct{ dir, name string }
	met, queue := map[string]bool{dir: true}, []at{{dir, name}}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]
		if !vendored(filepath.ToSlash(q.dir)) {
			continue
		}
		facts, err := p.facts(q.dir)
		if err != nil || facts.Reads || slices.Contains(loaders, q.name) {
			return q.name
		}
		for _, need := range facts.Needs {
			if d, ok := installedIn(q.dir, need); ok && !met[d] && !runnerOwn(need) {
				met[d] = true
				queue = append(queue, at{d, need})
			}
		}
	}
	return ""
}

func (p *Packages) facts(dir string) (packageFacts, error) {
	manifest := filepath.Join(dir, "package.json")
	info, err := os.Stat(manifest)
	if err != nil {
		return packageFacts{}, err
	}
	stamp := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if f, ok := p.known[dir]; ok && f.Stamp == stamp {
		return f, nil
	}
	raw, err := os.ReadFile(filepath.Clean(manifest))
	if err != nil {
		return packageFacts{}, err
	}
	var needs struct {
		Dependencies map[string]any `json:"dependencies"`
		Optional     map[string]any `json:"optionalDependencies"`
		Peer         map[string]any `json:"peerDependencies"`
	}
	if err := json.Unmarshal(raw, &needs); err != nil {
		return packageFacts{}, err
	}
	f := packageFacts{Stamp: stamp}
	all := map[string]any{}
	for _, m := range []map[string]any{needs.Dependencies, needs.Optional, needs.Peer} {
		maps.Copy(all, m)
	}
	f.Needs = slices.Sorted(maps.Keys(all))
	if f.Reads, err = textReads(dir); err != nil {
		return packageFacts{}, err
	}
	p.next[dir] = f
	return f, nil
}

func textReads(dir string) (bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer root.Close()
	reads := false
	err = fs.WalkDir(root.FS(), ".", func(f string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "node_modules":
			return fs.SkipDir
		case d.IsDir() || !d.Type().IsRegular():
			return nil
		case path.Ext(f) == ".node":
			reads = true
			return fs.SkipAll
		case !source(f) || strings.Contains(path.Base(f), ".d."):
			return nil
		}
		raw, err := root.ReadFile(f)
		if err != nil {
			return err
		}
		if packageReads.Match(raw) {
			reads = true
			return fs.SkipAll
		}
		return nil
	})
	return reads, err
}

func installedIn(from, name string) (string, bool) {
	for d := from; ; d = filepath.Dir(d) {
		base := filepath.Join(d, "node_modules")
		if filepath.Base(d) == "node_modules" {
			base = d
		}
		if real, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(name))); err == nil {
			return real, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}

// SetupPackages are the installed packages the config runs beside the tests: setup files, test environments, a globalSetup or globalTeardown.
func (p Project) SetupPackages() []string {
	var out []string
	for _, f := range append(p.setup(), p.TestEnvironment) {
		parts := strings.Split(filepath.ToSlash(f), "/")
		for i := len(parts) - 1; i > 0; i-- {
			if parts[i-1] != "node_modules" {
				continue
			}
			name := parts[i]
			if strings.HasPrefix(name, "@") && i+1 < len(parts) {
				name += "/" + parts[i+1]
			}
			out = append(out, name)
			break
		}
	}
	return out
}
