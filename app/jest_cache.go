package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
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
	"time"

	"github.com/versatile-sh/vtc/internal/jsgraph"
	"github.com/versatile-sh/vtc/internal/resultcache"
	"github.com/versatile-sh/vtc/internal/split/jest"
)

const jestReplayName = "replay.json"

type jestReplay struct {
	Listed    int                 `json:"listed"`
	Selected  int                 `json:"selected"`
	Affected  bool                `json:"affected,omitempty"`
	Selection string              `json:"selection,omitempty"`
	Entries   []resultcache.Entry `json:"entries"`
	Keys      map[string]string   `json:"keys"`
	Held      map[string]string   `json:"held,omitempty"`
	Ran       int                 `json:"ran"`
	Reason    string              `json:"reason,omitempty"`
}

func jestResultCache(env Env) string {
	if choice, _ := env.lookup("VTC_RESULT_CACHE"); choice != "on" {
		return ""
	}
	return resultcache.Dir(env.cache())
}

type jestGraph struct {
	root    string
	listing jest.Listing
	cache   string
	once    sync.Once
	project jest.Project
	graph   *jsgraph.Graph
	err     error
}

func (g *jestGraph) build() (jest.Project, *jsgraph.Graph, error) {
	g.once.Do(func() {
		if g.project, g.err = jest.SoleProject(g.listing); g.err != nil {
			return
		}
		cfg, err := g.project.Graph(g.root, g.cache, time.Now)
		if err != nil {
			g.err = err
			return
		}
		g.graph, g.err = jsgraph.Build(g.root, cfg)
	})
	return g.project, g.graph, g.err
}

type ignorer interface {
	Ignored(ctx context.Context, dir string, paths []string) ([]string, error)
	IgnoredTree(ctx context.Context, dir string) ([]string, error)
}

func jestUnlisted(ctx context.Context, env Env, dir string) (bool, error) {
	git, ok := env.Registry.Repo.(ignorer)
	if !ok {
		return true, nil
	}
	ignored, err := git.IgnoredTree(ctx, dir)
	return slices.ContainsFunc(ignored, func(f string) bool {
		return !slices.ContainsFunc(strings.Split(f, "/"), func(part string) bool { return part == "node_modules" || part == stateDir })
	}), err
}

func jestConfigLoads(root string, loaded, changed []string) string {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	for _, f := range loaded {
		if rel, err := filepath.Rel(root, f); err == nil && slices.Contains(changed, filepath.ToSlash(rel)) {
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

func jestIgnored(ctx context.Context, env Env, dir string, reached map[string][]string) (map[string]bool, error) {
	git, ok := env.Registry.Repo.(ignorer)
	if !ok {
		return nil, errors.New("git cannot be asked for the files it ignores")
	}
	all := slices.Concat(slices.Collect(maps.Values(reached))...)
	slices.Sort(all)
	names, err := git.Ignored(ctx, dir, slices.Compact(all))
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

func jestSelectAffected(ctx context.Context, env Env, req jestAssignRequest, g *jestGraph, paths []string) ([]string, string) {
	if req.Unknown != "" {
		return paths, "every test file runs: " + req.Unknown
	}
	project, graph, err := g.build()
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	dir := req.Options.Dir
	if f := jestConfigLoads(dir, g.listing.Loaded, req.Changed); f != "" {
		return paths, "every test file runs: " + f + ", which the Jest config loads, changed"
	}
	if f := project.Ambient(dir, req.Changed); f != "" {
		return paths, "every test file runs: " + f + " declares types for all of them"
	}
	if f, err := resultcache.EditedPackage(dir); err != nil {
		return paths, "every test file runs: " + err.Error()
	} else if f != "" {
		return paths, "every test file runs: " + f + " is newer than the install record"
	}
	affected, all, reason := graph.Affected(req.Changed, paths)
	if all {
		return affected, "every test file runs: " + reason
	}
	secret, err := jestUnlisted(ctx, env, dir)
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	mayRead := len(req.Changed) > 0 || secret
	reader := &jest.FileReader{Root: dir}
	shared := graph.Shared()
	for _, f := range shared {
		reads := reader.Reads(f)
		if jest.IsConfig(f) {
			reads = reader.ConfigReads(f)
		}
		if reads && mayRead {
			return paths, "every test file runs: " + f + ", which all of them may load, may read the change"
		}
	}
	packages := jest.OpenPackages(dir, req.Graph)
	if by, err := jestConfigPackage(graph, project, packages, dir, packages.Reader); err != nil {
		return paths, "every test file runs: " + err.Error()
	} else if by != "" && mayRead {
		return paths, "every test file runs: the package " + by + ", which the Jest config runs, may read the change"
	}
	if by := packages.Tool(dir, project, shared); by != "" && mayRead {
		return paths, "every test file runs: the package " + by + ", which the transform uses, may read the change"
	}
	reached := map[string][]string{"": shared}
	names := make([]string, len(paths))
	for i, p := range paths {
		if names[i], err = jest.RelPath(dir, p); err != nil {
			return paths, "every test file runs: " + err.Error()
		}
		reached[names[i]] = graph.Reached(names[i])
	}
	ignored, err := jestIgnored(ctx, env, dir, reached)
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	hidden := func(f string) bool { return ignored[f] }
	if i := slices.IndexFunc(shared, hidden); i >= 0 {
		return paths, "every test file runs: git ignores " + shared[i] + ", which all of them may load, so its changes are not known"
	}
	var out []string
	unseen, readers := 0, 0
	for i, p := range paths {
		switch files := reached[names[i]]; {
		case slices.Contains(affected, p):
		case slices.ContainsFunc(files, hidden):
			unseen++
		case mayRead && (reader.Reads(files...) || jestPackage(graph, packages.Reader, dir, names[i]) != ""):
			readers++
		default:
			continue
		}
		out = append(out, p)
	}
	_ = packages.Save()
	if readers > 0 {
		reason += fmt.Sprintf(", %d more may read files or start processes", readers)
	}
	if unseen > 0 {
		reason += fmt.Sprintf(", %d more import a file git ignores", unseen)
	}
	return out, reason
}

func jestPackage(graph *jsgraph.Graph, ask func(from, name string) string, dir, test string) string {
	outside, _ := graph.Beyond(test, func(string) bool { return false })
	for _, o := range outside {
		if name := jest.PackageOf(o); name != "" {
			if by := ask(filepath.Join(dir, filepath.FromSlash(path.Dir(test))), name); by != "" {
				return by
			}
		}
	}
	return ""
}

func jestConfigPackage(graph *jsgraph.Graph, project jest.Project, packages *jest.Packages, dir string, ask func(from, name string) string) (string, error) {
	for _, name := range project.SetupPackages() {
		if by := ask(dir, name); by != "" {
			return by, nil
		}
	}
	modules, err := project.Modules(dir)
	if err != nil {
		return "", err
	}
	for _, m := range modules {
		of := ask
		if jest.IsBabelConfig(m) {
			of = packages.PluginReader
		}
		if by := jestPackage(graph, of, dir, m); by != "" {
			return by, nil
		}
	}
	return "", nil
}

func jestReplayLookup(req jestAssignRequest, g *jestGraph, plan jest.Plan, keep []string, replay *jestReplay) []string {
	replay.Keys, replay.Held, replay.Ran = map[string]string{}, map[string]string{}, len(keep)
	if req.Cache == "" {
		return keep
	}
	root := req.Options.Dir
	g.listing.Whole = req.RunAll
	project, graph, err := g.build()
	if err != nil {
		replay.Reason = err.Error()
		return keep
	}
	facts, err := jest.Facts(root, g.listing, project, graph.Inputs, req.Options.Args, jest.UserEnv(os.Environ()))
	if err != nil {
		replay.Reason = err.Error()
		return keep
	}
	keyer, err := resultcache.NewKeyer(root, facts)
	if err != nil {
		replay.Reason = err.Error()
		return keep
	}
	store, err := resultcache.Open(req.Cache, 0, time.Now)
	if err != nil {
		replay.Reason = err.Error()
		return keep
	}
	kept := req.Graph
	if f, err := resultcache.EditedPackage(root); err != nil || f != "" {
		kept = ""
	}
	packages := jest.OpenPackages(root, kept)
	by, err := jestConfigPackage(graph, project, packages, root, packages.Opener)
	if err != nil {
		replay.Reason = err.Error()
		return keep
	}
	if by = cmp.Or(by, packages.Tool(root, project, graph.Shared())); by != "" {
		replay.Reason = "the package " + by + ", which the Jest config runs, depends on more than files"
		return keep
	}
	reader := &jest.FileReader{Root: root}
	run := make([]string, 0, len(keep))
	for _, p := range keep {
		rel, err := jest.RelPath(root, p)
		if err != nil || plan.Repeats[rel] > 1 {
			run = append(run, p)
			continue
		}
		files, complete := graph.Inputs(rel)
		complete = complete && !reader.Open(append(slices.Clone(files), rel)...) && jestPackage(graph, packages.Opener, root, rel) == ""
		key, err := keyer.Key(rel, resultcache.Inputs{Files: files, Complete: complete})
		if err != nil {
			run = append(run, p)
			continue
		}
		if e, ok := store.Lookup(key); ok && e.File == rel {
			replay.Held[rel] = key
			if !req.RunAll {
				replay.Entries = append(replay.Entries, e)
				continue
			}
		}
		replay.Keys[rel] = key
		run = append(run, p)
	}
	_ = packages.Save()
	if len(run) == 0 && project.OrphanSnapshot() {
		replay.Entries, run = nil, keep
	}
	replay.Ran = len(run)
	return run
}

func readJestReplay(dir string) (jestReplay, bool, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, jestReplayName)))
	if errors.Is(err, os.ErrNotExist) {
		return jestReplay{}, false, nil
	}
	if err != nil {
		return jestReplay{}, false, err
	}
	var replay jestReplay
	if err := json.Unmarshal(raw, &replay); err != nil {
		return jestReplay{}, false, fmt.Errorf("%s: %w", jestReplayName, err)
	}
	return replay, true, nil
}

func jestReplayMerge(env Env, dir, cacheDir string, replay jestReplay, rec *jestRecord, reports []jest.Results, stdout io.Writer) ([]jest.Results, error) {
	if len(reports) == 0 {
		return reports, nil
	}
	reportPath := filepath.Join(dir, "report-0.json")
	base, _ := os.ReadFile(filepath.Clean(reportPath))
	if start := bytes.IndexByte(base, '{'); start >= 0 {
		base = base[start:]
	} else {
		base = nil
	}
	if replay.Ran > 0 {
		switch clean, failed := jestRunEnd(rec.ExitCodes[0], base); {
		case clean:
			jestReplayStore(env, cacheDir, jestCleanKeys(env.Dir, replay.Keys, base), base, reports[0])
		case !failed:
			jestReplayForget(env, cacheDir, replay.Held)
			if len(replay.Keys)+len(replay.Held) > 0 {
				fmt.Fprintf(stdout, "note     jest did not end clean (exit %d) and no failed test says why: no result is kept, the next run starts every file\n", rec.ExitCodes[0])
			}
		}
	}
	if len(replay.Entries) == 0 {
		return reports, nil
	}
	if replay.Ran == 0 {
		base = nil
	}
	merged, ok, err := resultcache.Merge(resultcache.Jest, base, env.Dir, replay.Entries)
	if err != nil {
		return nil, err
	}
	if err := pwWrite(reportPath, merged); err != nil {
		return nil, err
	}
	res, err := jest.ParseResults(env.Dir, merged)
	if err != nil {
		return nil, err
	}
	reports[0] = res
	switch {
	case !ok:
		rec.ExitCodes[0] = max(rec.ExitCodes[0], 1)
	case replay.Ran == 0:
		rec.ExitCodes[0] = 0
	}
	return reports, nil
}

func jestRunEnd(exit int, report []byte) (clean, failed bool) {
	var head struct {
		Success bool `json:"success"`
		Tests   int  `json:"numFailedTests"`
		Suites  int  `json:"numFailedTestSuites"`
	}
	if len(report) == 0 || json.Unmarshal(report, &head) != nil {
		return false, false
	}
	failed = head.Tests+head.Suites > 0
	return exit == 0 && head.Success && !failed, failed
}

func jestReplayForget(env Env, cacheDir string, held map[string]string) {
	if len(held) == 0 {
		return
	}
	store, err := resultcache.Open(cacheDir, 0, env.Now)
	if err != nil {
		return
	}
	for _, key := range held {
		_ = store.Forget(key)
	}
}

func jestReplayStore(env Env, cacheDir string, keys map[string]string, base []byte, res jest.Results) {
	if len(keys) == 0 || len(base) == 0 {
		return
	}
	fragments, err := resultcache.Fragments(resultcache.Jest, base, env.Dir)
	if err != nil {
		return
	}
	store, err := resultcache.Open(cacheDir, 0, env.Now)
	if err != nil {
		return
	}
	durations := map[string]time.Duration{}
	for _, f := range res.Files {
		durations[f.Path] = f.Duration()
	}
	for rel, key := range keys {
		if fragment, ok := fragments[rel]; ok {
			_ = store.Store(key, resultcache.Entry{Tool: resultcache.Jest, File: rel, Fragment: fragment, Duration: durations[rel]})
		}
	}
	_ = store.Prune()
}
