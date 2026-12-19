package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/internal/jsgraph"
	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/playwright"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

// JSImports returns what the absolute file under root imports, transitively, plus the closures of the root-relative global files.
// Complete false keeps the file out of the cache; a nil JSImports in the registry takes the jsgraph import graph of root.
type JSImports func(root string, global []string, file string) (resultcache.Inputs, error)

func graphImports(cacheDir string, now port.Clock) JSImports {
	var once sync.Once
	var g *jsgraph.Graph
	var err error
	return func(root string, global []string, file string) (resultcache.Inputs, error) {
		once.Do(func() { g, err = jsgraph.Build(root, jsgraph.Config{Global: global, CacheDir: cacheDir, Now: now}) })
		if err != nil {
			return resultcache.Inputs{}, err
		}
		files, complete := g.Inputs(file)
		var outside []string
		for _, f := range append([]string{file}, global...) {
			more, _ := g.Beyond(f, func(string) bool { return false })
			outside = append(outside, more...)
		}
		return resultcache.Inputs{Files: files, Complete: complete, Outside: outside}, nil
	}
}

type pwCache struct {
	store  *resultcache.Cache
	whole  map[string]int
	keys   map[string]string
	hits   []resultcache.Entry
	replay map[string]bool
	unkept []string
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
	if !t.opts.SelfContained && (file.Cache.Served || len(file.Cache.Origins) > 0) {
		return nil, "the suite uses a web server, and what that server asks is in no key; server: " + playwrightsplit.SelfContained + " in the split promises that it depends on the files of this checkout alone"
	}
	if why := playwright.ForeignServer(ctx, file.Cache.Origins); why != "" {
		return nil, why
	}
	lockfile, err := playwright.Lockfile(t.dir)
	if err != nil || lockfile == "" {
		return nil, "no package manager lockfile"
	}
	ambient, err := resultcache.Ambient(t.dir)
	if err != nil {
		return nil, err.Error()
	}
	modules, err := resultcache.Modules(t.dir, modulesMemo(env, t.dir))
	if err != nil {
		return nil, "node_modules could not be read: " + err.Error()
	}
	lockfile = strings.Join([]string{lockfile, ambient, modules}, "\n")
	browsers, err := playwright.Browsers(t.dir, t.environ)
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
	root := filepath.Join(t.dir, filepath.FromSlash(file.Cache.Root))
	inputs := map[string]resultcache.Inputs{}
	unkept := map[string]string{}
	var all []string
	var specs []string
	for _, f := range file.Plan.Files() {
		spec := filepath.Join(root, filepath.FromSlash(f))
		in, err := imports(t.dir, file.Cache.Global, spec)
		if err != nil || !in.Complete {
			continue
		}
		texts, err := textsOf(t.dir, append([]string{spec}, in.Files...))
		if err != nil {
			continue
		}
		if why := playwright.Unchecked(texts, in.Outside, file.Cache.Origins); why != "" {
			unkept[f] = why
		} else if word := playwright.Reaches(texts); word != "" && !t.opts.SelfContained {
			unkept[f] = "it may ask a server (" + word + ")"
		}
		all = append(all, texts...)
		inputs[f] = in
		specs = append(specs, path.Join(file.Cache.Root, f))
	}
	world, err := playwright.World(t.dir, *file.Cache, skip, specs)
	if err != nil {
		return nil, err.Error()
	}
	if world == "" {
		return nil, "the repository is too big to digest, or a link leaves it"
	}
	environ := resultcache.EnvKey(t.environ)
	maps.Copy(environ, resultcache.NamedEnv(t.environ, all))
	keyer, err := resultcache.NewKeyer(t.dir, resultcache.Facts{
		Tool: resultcache.Playwright, Version: file.Version, Config: world, Lockfile: lockfile, Runtime: runtime,
		Browsers: browsers, Env: environ, Args: file.Plan.Args,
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
		in, ok := inputs[f]
		if !ok {
			continue
		}
		if why := unkept[f]; why != "" {
			c.unkept = append(c.unkept, f+": "+why)
			continue
		}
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
	if len(c.keys) == 0 && len(c.unkept) > 0 {
		return nil, "no key holds what its files depend on (" + c.unkept[0] + ")"
	}
	if len(c.keys) == 0 {
		return nil, "no test file of this shard has a complete import graph"
	}
	return c, ""
}

func textsOf(dir string, files []string) ([]string, error) {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, filepath.FromSlash(f))
		}
		if !playwright.IsScript(f) {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			return nil, err
		}
		out = append(out, string(raw))
	}
	return out, nil
}

func modulesMemo(env Env, dir string) string {
	return filepath.Join(env.cache(), "vtc", "modules", projectKey(dir))
}

func (c *pwCache) finish(reportPath string, ran bool, exit int, keysNow func() map[string]string, stdout io.Writer) (bool, error) {
	var raw []byte
	if ran {
		var err error
		if raw, err = os.ReadFile(filepath.Clean(reportPath)); err != nil {
			return false, err
		}
	}
	stored, moved, why := 0, 0, ""
	var now map[string]string
	if len(raw) > 0 {
		var err error
		if why, err = playwright.Unproven(raw, exit); err != nil {
			return false, err
		}
	}
	if len(raw) > 0 && why == "" {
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
			if now == nil {
				now = keysNow()
			}
			if now[f] != key {
				moved++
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
	line := fmt.Sprintf("cache    %s replayed, %s stored", plural(len(c.hits), "file"), plural(stored, "file"))
	if why != "" {
		line += ": " + why
	}
	if moved > 0 {
		line += fmt.Sprintf("; %s passed but not kept, since something it depends on changed while it ran", plural(moved, "file"))
	}
	if len(c.unkept) > 0 {
		line += fmt.Sprintf("; %s always run, as %s", plural(len(c.unkept), "file"), c.unkept[0])
	}
	fmt.Fprintln(stdout, line)
	if len(c.hits) == 0 {
		return true, nil
	}
	merged, ok, err := resultcache.Merge(resultcache.Playwright, raw, "", c.hits)
	if err != nil {
		return false, err
	}
	return ok, pwWrite(reportPath, merged)
}
