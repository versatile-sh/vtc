package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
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

func jestSelectAffected(req jestAssignRequest, g *jestGraph, paths []string) ([]string, string) {
	if req.Unknown != "" {
		return paths, "every test file runs: " + req.Unknown
	}
	project, graph, err := g.build()
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	affected, all, reason := graph.Affected(req.Changed, paths)
	if all {
		return affected, "every test file runs: " + reason
	}
	if len(req.Changed) == 0 {
		return affected, reason
	}
	reader := &jest.FileReader{Root: req.Options.Dir}
	reads := func(rel string) bool {
		files, _ := graph.Inputs(rel)
		return reader.Reads(append(slices.Clone(files), rel)...)
	}
	modules, err := project.Modules(req.Options.Dir)
	if err != nil {
		return paths, "every test file runs: " + err.Error()
	}
	for _, rel := range modules {
		files, _ := graph.Inputs(rel)
		for _, f := range append([]string{rel}, files...) {
			if reader.Reads(f) {
				return paths, "every test file runs: " + f + ", which all of them load, may read the change"
			}
		}
	}
	var out []string
	for _, p := range paths {
		rel, err := jest.RelPath(req.Options.Dir, p)
		if slices.Contains(affected, p) || err != nil || reads(rel) {
			out = append(out, p)
		}
	}
	if more := len(out) - len(affected); more > 0 {
		reason += fmt.Sprintf(", %d more may read files or start processes", more)
	}
	return out, reason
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
	reader := &jest.FileReader{Root: root}
	run := make([]string, 0, len(keep))
	for _, p := range keep {
		rel, err := jest.RelPath(root, p)
		if err != nil || plan.Repeats[rel] > 1 {
			run = append(run, p)
			continue
		}
		files, complete := graph.Inputs(rel)
		complete = complete && !reader.Open(append(slices.Clone(files), rel)...)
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
