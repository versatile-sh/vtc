package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/versatile-sh/shinsoku/jsgraph"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/resultcache"
	"github.com/versatile-sh/shinsoku/split/playwright"
)

// JSImports returns the files the absolute file under the step directory root imports, transitively; Complete false keeps it out of the cache.
// A nil JSImports in the registry takes the jsgraph import graph of the step directory.
type JSImports func(root, file string) (resultcache.Inputs, error)

func graphImports(cacheDir string, now port.Clock) JSImports {
	var once sync.Once
	var g *jsgraph.Graph
	var err error
	return func(root, file string) (resultcache.Inputs, error) {
		once.Do(func() { g, err = jsgraph.Build(root, jsgraph.Config{CacheDir: cacheDir, Now: now}) })
		if err != nil {
			return resultcache.Inputs{}, err
		}
		files, complete := g.Inputs(file)
		return resultcache.Inputs{Files: files, Complete: complete}, nil
	}
}

type pwCache struct {
	store  *resultcache.Cache
	whole  map[string]int
	keys   map[string]string
	hits   []resultcache.Entry
	replay map[string]bool
}

func openPlaywrightCache(ctx context.Context, env Env, t playwrightTarget, file playwright.File, shard int) (*pwCache, string) {
	if file.Cache == nil {
		return nil, "the plan names no rootDir, test directory or config; plan again with this version"
	}
	if file.Cache.Dependent {
		return nil, "a project depends on another, whose setup no spec imports"
	}
	imports := env.Registry.JSImports
	if imports == nil {
		imports = graphImports(filepath.Join(env.Dir, stateDir, "jsgraph", t.step.ID), env.Now)
	}
	whole := file.Plan.Whole(shard)
	if len(whole) == 0 {
		return nil, "no file runs whole in this shard (shared projects, Playwright's own shards or files cut across shards)"
	}
	lockfile, err := playwright.Lockfile(t.dir)
	if err != nil || lockfile == "" {
		return nil, "no package manager lockfile"
	}
	browsers, err := playwright.Browsers(t.dir)
	if err != nil {
		return nil, "no playwright-core/browsers.json to read the browser builds from"
	}
	runtime, err := t.tests.Runtime(ctx, t.dir)
	if err != nil {
		return nil, "node could not report its version"
	}
	var skip []string
	if file.Tree != nil {
		skip = file.Tree.Skip
	}
	world, err := playwright.World(t.dir, *file.Cache, skip)
	if err != nil || world == "" {
		return nil, "the repository is too big or unreadable to digest"
	}
	var global []string
	for _, g := range file.Cache.Global {
		abs := filepath.Join(t.dir, filepath.FromSlash(g))
		in, err := imports(t.dir, abs)
		if err != nil || !in.Complete {
			return nil, "the config or a global setup has no complete import graph"
		}
		global = append(append(global, abs), in.Files...)
	}
	root := filepath.Join(t.dir, filepath.FromSlash(file.Cache.Root))
	keyer, err := resultcache.NewKeyer(t.dir, resultcache.Facts{
		Tool: resultcache.Playwright, Version: file.Version, Config: world, Lockfile: lockfile, Runtime: runtime,
		Browsers: browsers, Env: resultcache.AllowedEnv(t.environ, playwright.EnvNames(t.environ)...), Args: file.Plan.Args,
		StopAfter: file.Cache.StopAfter,
	})
	if err != nil {
		return nil, err.Error()
	}
	store, err := resultcache.Open(resultcache.Dir(env.cache()), 0, env.Now)
	if err != nil {
		return nil, err.Error()
	}
	c := &pwCache{store: store, whole: whole, keys: map[string]string{}, replay: map[string]bool{}}
	files := make([]string, 0, len(whole))
	for f := range whole {
		files = append(files, f)
	}
	slices.Sort(files)
	for _, f := range files {
		spec := filepath.Join(root, filepath.FromSlash(f))
		in, err := imports(t.dir, spec)
		if err != nil {
			continue
		}
		in.Files = append(in.Files, global...)
		key, err := keyer.Key(spec, in)
		if err != nil {
			continue
		}
		c.keys[f] = key
		if e, ok := store.Lookup(key); ok && e.File == f {
			c.hits = append(c.hits, e)
			c.replay[f] = true
		}
	}
	if len(c.keys) == 0 {
		return nil, "no test file of this shard has a complete import graph"
	}
	return c, ""
}

func (c *pwCache) finish(reportPath string, ran bool, stdout io.Writer) (bool, error) {
	var raw []byte
	if ran {
		var err error
		if raw, err = os.ReadFile(filepath.Clean(reportPath)); err != nil {
			return false, err
		}
	}
	stored := 0
	if len(raw) > 0 {
		fragments, err := resultcache.Fragments(resultcache.Playwright, raw, "")
		if err != nil {
			return false, err
		}
		for f, want := range c.whole {
			key, ok := c.keys[f]
			fragment, ran := fragments[f]
			if !ok || !ran || c.replay[f] {
				continue
			}
			n, took, err := playwright.FragmentTests(fragment)
			if err != nil || n != want {
				continue
			}
			err = c.store.Store(key, resultcache.Entry{Tool: resultcache.Playwright, File: f, Fragment: bytes.Clone(fragment), Duration: took})
			switch {
			case err == nil:
				stored++
			case !errors.Is(err, resultcache.ErrUncacheable):
				fmt.Fprintf(stdout, "note     result cache: %v\n", err)
			}
		}
	}
	if stored > 0 {
		if err := c.store.Prune(); err != nil {
			fmt.Fprintf(stdout, "note     result cache: %v\n", err)
		}
	}
	fmt.Fprintf(stdout, "cache    %s replayed, %s stored\n", plural(len(c.hits), "file"), plural(stored, "file"))
	if len(c.hits) == 0 {
		return true, nil
	}
	merged, ok, err := resultcache.Merge(resultcache.Playwright, raw, "", c.hits)
	if err != nil {
		return false, err
	}
	return ok, pwWrite(reportPath, merged)
}
