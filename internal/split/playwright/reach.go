package playwright

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/jsgraph"
	"github.com/versatile-sh/vtc/port"
)

type reachConfig struct {
	config   string
	setup    []string
	testDirs []string
	needed   map[string]bool
	blind    bool
	server   serverInfo
	served   bool
}

var scriptExts = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// Reach is what a change reaches in a suite: All with the Reason, or the Listing narrowed to the tests it reaches, maybe none.
// Listing holds every test when All is set. Skipped lists the changed files a coverage map could not place and that provably cannot affect a run.
type Reach struct {
	All     bool
	Reason  string
	Listing Listing
	Skipped []Skip
	Why     map[string]string

	setup []Test
}

// Graph is where the import graph keeps its scan cache and the clock that lets it trust a stat stamp; a zero Graph hashes every file.
type Graph struct {
	CacheDir string
	Now      port.Clock
}

// Reached lists the suite and narrows it to the tests whose specs import a changed file, by the import graph of dir, from the absolute changed paths.
// It answers All when unsure: no base, the config, a global setup, a script outside the test directories, a non-script other than a changeset or a README-like file, or one a script names, changed, the graph fails or says so, or a reached test is a dependency of another project.
func (t *Tests) Reached(ctx context.Context, dir string, args []string, base string, changed []string, graph Graph) (Reach, error) {
	return t.ReachedBy(ctx, dir, args, base, changed, graph, nil)
}

// ReachedBy is Reached with a coverage map judged against the run that made it: a changed application file selects the specs that exercised it.
// A file the map does not know, a file that is gone or a spec with no clean record runs every test or that spec; with no map it is Reached.
func (t *Tests) ReachedBy(ctx context.Context, dir string, args []string, base string, changed []string, graph Graph, cov *Coverage) (Reach, error) {
	l, err := t.List(ctx, dir, args)
	if err != nil {
		return Reach{}, err
	}
	all := func(reason string) (Reach, error) { return Reach{All: true, Reason: reason, Listing: l}, nil }
	if base == "" {
		return all("no base revision to compare with")
	}
	cfg := jsgraph.Config{CacheDir: graph.CacheDir, Now: graph.Now}
	for _, g := range append([]string{l.reach.config}, l.reach.setup...) {
		if rel, ok := relativeTo(dir, g); ok && g != "" && !strings.HasPrefix(rel, "..") {
			cfg.Global = append(cfg.Global, rel)
		}
	}
	var built *jsgraph.Graph
	var buildErr error
	build := func() (*jsgraph.Graph, error) {
		if built == nil && buildErr == nil {
			built, buildErr = jsgraph.Build(dir, cfg)
		}
		return built, buildErr
	}
	specs := make([]string, 0, len(l.Tests))
	for _, test := range l.Tests {
		if p := filepath.Join(l.Root, filepath.FromSlash(test.File)); !slices.Contains(specs, p) {
			specs = append(specs, p)
		}
	}
	var app, shared, loose []string
	var skipped []Skip
	var judged *judge
	if cov != nil {
		moved := slices.Concat(changed, cov.abs(cov.Changed))
		if why := l.reach.hard(moved); why != "" {
			return all(why)
		}
		var graphed []string
		graphed, app = l.reach.sides(moved)
		if len(app) > 0 || slices.ContainsFunc(graphed, func(f string) bool { return !slices.Contains(specs, f) }) {
			rel := make([]string, 0, len(specs))
			for _, sp := range specs {
				r, ok := cov.rel(sp)
				if !ok {
					return all("a spec lies outside the project root: " + sp)
				}
				rel = append(rel, r)
			}
			judged = newJudge(cov, l.reach, build, dir, rel)
			graphed, skipped = judged.leaveOutTests(graphed, specs, rel)
			var more []Skip
			app, more = judged.leaveOut(app, rel)
			skipped = append(skipped, more...)
		}
		shared = cov.appFiles(graphed)
		changed = graphed
		covered := cov.appFiles(app)
		if len(covered) != len(app) {
			for _, f := range app {
				if !slices.Contains(covered, f) {
					return all(fmt.Sprintf("%s changed since the base but not since the coverage map, which cannot vouch for it%s", slashed(cov, f), judged.notes()))
				}
			}
		}
		app = covered
	} else {
		var why string
		if why, loose = l.reach.unsure(changed); why != "" {
			return all(why)
		}
	}
	g, err := build()
	if err != nil {
		return all("the import graph could not be built: " + err.Error())
	}
	if len(loose) > 0 && g.Names(loose) {
		return all(fmt.Sprintf("%s is not a script and a script names it", loose[0]))
	}
	changed = slices.DeleteFunc(slices.Clone(changed), func(f string) bool { return slices.Contains(loose, filepath.Clean(f)) })
	affected, every, reason := g.Affected(changed, specs)
	if every {
		return all(reason)
	}
	helpers := slices.DeleteFunc(slices.Clone(changed), func(f string) bool { return slices.Contains(specs, filepath.Clean(f)) })
	if user := l.otherUsers(g, dir, helpers, changed, specs); user != "" {
		return all(user)
	}
	hit := make(map[string]bool, len(affected))
	why := map[string]string{}
	pick := func(p, reason string) {
		p = filepath.Clean(p)
		hit[p] = true
		if why[p] == "" {
			why[p] = reason
		}
	}
	for _, p := range affected {
		pick(p, "its imports reach a changed file")
	}
	if len(helpers)+len(app) > 0 {
		for _, p := range specs {
			if why := wideReader(g, p); why != "" {
				pick(p, why)
			}
		}
	}
	if len(app)+len(shared) > 0 {
		rel := make([]string, 0, len(specs))
		for _, sp := range specs {
			r, ok := cov.rel(sp)
			if !ok {
				return all("a spec lies outside the project root: " + sp)
			}
			rel = append(rel, r)
		}
		by := cov.Map.Reached(cov.Root, cov.relative(app), rel)
		if by.All {
			return all(by.Reason + judged.notes())
		}
		if len(app) > 0 {
			imported, every, reason := g.Importers(app, specs)
			if every {
				return all(reason + judged.notes())
			}
			for _, p := range imported {
				pick(p, "its imports reach a changed application file")
			}
		}
		exercised := cov.Map.Exercised(cov.relative(shared), rel)
		for s := range exercised {
			by.Specs[s] = true
		}
		for i, sp := range specs {
			switch {
			case exercised[rel[i]]:
				pick(sp, "its record exercised a changed file")
			case by.Specs[rel[i]] && len(cov.Map.Specs[rel[i]]) == 0:
				pick(sp, "no clean coverage record")
			case by.Specs[rel[i]]:
				pick(sp, "its record exercised a changed application file")
			}
		}
	}
	narrowed := l
	narrowed.Tests = slices.DeleteFunc(slices.Clone(l.Tests), func(test Test) bool {
		abs := filepath.Join(l.Root, filepath.FromSlash(test.File))
		if hit[abs] {
			return false
		}
		if spec, ok := covRel(cov, abs); ok && slices.Contains(cov.Map.Skips[spec], test.ID) {
			why[abs] = "a test its record skipped has no coverage of its own"
			return false
		}
		return true
	})
	if l.reach.blind {
		return all("Playwright did not say which projects others depend on")
	}
	if i := slices.IndexFunc(narrowed.Tests, func(test Test) bool { return l.reach.needed[test.Project] }); i >= 0 {
		return all(fmt.Sprintf("%s belongs to project %s, which other projects depend on", narrowed.Tests[i].ID, narrowed.Tests[i].Project))
	}
	r := Reach{Listing: narrowed, Skipped: skipped, Why: why, setup: l.setup()}
	if planned := r.Planned().Tests; slices.ContainsFunc(planned, Test.unnamed) {
		return all(planned[slices.IndexFunc(planned, Test.unnamed)].ID + " has a title that holds › or a line break, or is empty, which no list of tests can name")
	}
	return r, nil
}

func (c reachConfig) unsure(changed []string) (string, []string) {
	if why := c.hard(changed); why != "" {
		return why, nil
	}
	var loose []string
	for _, f := range changed {
		f = filepath.Clean(f)
		inTests := slices.ContainsFunc(c.testDirs, func(d string) bool { return inside(d, f) })
		isScript := slices.Contains(scriptExts, strings.ToLower(filepath.Ext(f)))
		switch {
		case !isScript && (inTests || !inert(f)):
			return fmt.Sprintf("%s is not a script, so no import reaches it", f), nil
		case !isScript:
			loose = append(loose, f)
		case !inTests:
			return fmt.Sprintf("%s lies outside the test directories", f), nil
		}
	}
	return "", loose
}

func (c reachConfig) hard(changed []string) string {
	for _, f := range changed {
		f = filepath.Clean(f)
		switch {
		case c.config == "":
			return "the listing does not name its config file"
		case f == filepath.Clean(c.config):
			return fmt.Sprintf("the config %s changed", f)
		case slices.ContainsFunc(c.setup, func(s string) bool { return filepath.Clean(s) == f }):
			return fmt.Sprintf("the global setup or teardown %s changed", f)
		}
	}
	return ""
}

var inertNames = []string{"README.md", "CHANGELOG.md", "CONTRIBUTING.md", "LICENSE", "LICENSE.md", "LICENSE.txt"}

func inert(f string) bool {
	slash := filepath.ToSlash(f)
	return slices.Contains(strings.Split(slash, "/"), ".changeset") || slices.Contains(inertNames, filepath.Base(f))
}

func (c reachConfig) appSide(f string) string {
	switch {
	case !slices.Contains(scriptExts, strings.ToLower(filepath.Ext(f))):
		return fmt.Sprintf("%s is not a script, so no import reaches it", f)
	case !slices.ContainsFunc(c.testDirs, func(d string) bool { return inside(d, f) }):
		return fmt.Sprintf("%s lies outside the test directories", f)
	}
	return ""
}

func (c reachConfig) sides(changed []string) (tests, app []string) {
	for _, f := range changed {
		f = filepath.Clean(f)
		if c.appSide(f) == "" {
			tests = append(tests, f)
		} else {
			app = append(app, f)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(tests))), slices.Compact(slices.Sorted(slices.Values(app)))
}

func inside(dir, f string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), f)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func scripts(raws ...json.RawMessage) []string {
	var out []string
	for _, raw := range raws {
		var one string
		var many []string
		switch {
		case json.Unmarshal(raw, &one) == nil && one != "":
			out = append(out, one)
		case json.Unmarshal(raw, &many) == nil:
			out = append(out, many...)
		}
	}
	return out
}

func slashed(c *Coverage, abs string) string {
	if r, ok := c.rel(abs); ok {
		return r
	}
	return filepath.ToSlash(abs)
}

func covRel(cov *Coverage, abs string) (string, bool) {
	if cov == nil {
		return "", false
	}
	return cov.rel(abs)
}
