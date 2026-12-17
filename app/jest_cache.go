package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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
	Ran       int                 `json:"ran"`
	Reason    string              `json:"reason,omitempty"`
}

func jestResultCache(env Env) string {
	for _, kv := range env.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "VTC_RESULT_CACHE" && v == "off" {
			return ""
		}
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

func jestSelectAffected(req jestAssignRequest, g *jestGraph, paths []string) ([]string, string) {
	if req.Unknown != "" {
		return paths, "every test file runs: " + req.Unknown
	}
	_, graph, err := g.build()
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	affected, all, reason := graph.Affected(req.Changed, paths)
	if all {
		return affected, "every test file runs: " + reason
	}
	return affected, reason
}

func jestReplayLookup(req jestAssignRequest, g *jestGraph, plan jest.Plan, keep []string, replay *jestReplay) []string {
	replay.Keys, replay.Ran = map[string]string{}, len(keep)
	if req.Cache == "" {
		return keep
	}
	root := req.Options.Dir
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
	reader := &jest.FileReader{Root: root}
	run := make([]string, 0, len(keep))
	for _, p := range keep {
		rel, err := jest.RelPath(root, p)
		if err != nil || plan.Repeats[rel] > 1 {
			run = append(run, p)
			continue
		}
		files, complete := graph.Inputs(rel)
		complete = complete && !reader.Reads(slices.Concat([]string{rel}, sources(files))...)
		key, err := keyer.Key(rel, resultcache.Inputs{Files: files, Complete: complete})
		if err != nil {
			run = append(run, p)
			continue
		}
		if e, ok := store.Lookup(key); ok && e.File == rel {
			replay.Entries = append(replay.Entries, e)
			continue
		}
		replay.Keys[rel] = key
		run = append(run, p)
	}
	if len(run) == 0 && project.OrphanSnapshot() {
		replay.Entries, run = nil, keep
	}
	replay.Ran = len(run)
	return run
}

func sources(files []string) []string {
	var out []string
	for _, f := range files {
		switch path.Ext(f) {
		case ".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx":
			out = append(out, f)
		}
	}
	return out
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

func jestReplayMerge(env Env, dir, cacheDir string, replay jestReplay, rec *jestRecord, reports []jest.Results) ([]jest.Results, error) {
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
	jestReplayStore(env, cacheDir, jestCleanKeys(env.Dir, replay.Keys, base), base, reports[0])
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
