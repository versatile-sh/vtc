package playwright

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/jsgraph"
	"github.com/versatile-sh/shinsoku/port"
)

type reachConfig struct {
	config   string
	setup    []string
	testDirs []string
	needed   map[string]bool
}

var scriptExts = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// Reach is what a change reaches in a suite: All with the Reason, or the Listing narrowed to the tests it reaches, maybe none.
// Listing holds every test when All is set.
type Reach struct {
	All     bool
	Reason  string
	Listing Listing
}

// Graph is where the import graph keeps its scan cache and the clock that lets it trust a stat stamp; a zero Graph hashes every file.
type Graph struct {
	CacheDir string
	Now      port.Clock
}

// Reached lists the suite and narrows it to the tests whose specs import a changed file, by the import graph of dir, from the absolute changed paths.
// It answers All when unsure: no base, the config, a global setup, a script outside the test directories, a non-script in them or one a script names changed, the graph fails or says so, or a reached test is a dependency of another project.
func (t *Tests) Reached(ctx context.Context, dir string, args []string, base string, changed []string, graph Graph) (Reach, error) {
	l, err := t.List(ctx, dir, args)
	if err != nil {
		return Reach{}, err
	}
	all := func(reason string) (Reach, error) { return Reach{All: true, Reason: reason, Listing: l}, nil }
	if base == "" {
		return all("no base revision to compare with")
	}
	why, loose := l.reach.unsure(changed)
	if why != "" {
		return all(why)
	}
	cfg := jsgraph.Config{CacheDir: graph.CacheDir, Now: graph.Now}
	for _, g := range append([]string{l.reach.config}, l.reach.setup...) {
		if rel, ok := relativeTo(dir, g); ok && g != "" && !strings.HasPrefix(rel, "..") {
			cfg.Global = append(cfg.Global, rel)
		}
	}
	g, err := jsgraph.Build(dir, cfg)
	if err != nil {
		return all("the import graph could not be built: " + err.Error())
	}
	for _, f := range loose {
		if g.Names(f) {
			return all(fmt.Sprintf("%s is not a script and a script names it", f))
		}
	}
	changed = slices.DeleteFunc(slices.Clone(changed), func(f string) bool { return slices.Contains(loose, filepath.Clean(f)) })
	specs := make([]string, 0, len(l.Tests))
	for _, test := range l.Tests {
		if p := filepath.Join(l.Root, filepath.FromSlash(test.File)); !slices.Contains(specs, p) {
			specs = append(specs, p)
		}
	}
	affected, every, reason := g.Affected(changed, specs)
	if every {
		return all(reason)
	}
	hit := make(map[string]bool, len(affected))
	for _, p := range affected {
		hit[filepath.Clean(p)] = true
	}
	narrowed := l
	narrowed.Tests = slices.DeleteFunc(slices.Clone(l.Tests), func(test Test) bool {
		return !hit[filepath.Join(l.Root, filepath.FromSlash(test.File))]
	})
	if i := slices.IndexFunc(narrowed.Tests, func(test Test) bool { return l.reach.needed[test.Project] }); i >= 0 {
		return all(fmt.Sprintf("%s belongs to project %s, which other projects depend on", narrowed.Tests[i].ID, narrowed.Tests[i].Project))
	}
	return Reach{Listing: narrowed}, nil
}

func (c reachConfig) unsure(changed []string) (string, []string) {
	var loose []string
	for _, f := range changed {
		f = filepath.Clean(f)
		inTests := slices.ContainsFunc(c.testDirs, func(d string) bool { return inside(d, f) })
		isScript := slices.Contains(scriptExts, strings.ToLower(filepath.Ext(f)))
		switch {
		case c.config == "":
			return "the listing does not name its config file", nil
		case f == filepath.Clean(c.config):
			return fmt.Sprintf("the config %s changed", f), nil
		case slices.ContainsFunc(c.setup, func(s string) bool { return filepath.Clean(s) == f }):
			return fmt.Sprintf("the global setup or teardown %s changed", f), nil
		case !isScript && inTests:
			return fmt.Sprintf("%s is not a script, so no import reaches it", f), nil
		case !isScript:
			loose = append(loose, f)
		case !inTests:
			return fmt.Sprintf("%s lies outside the test directories", f), nil
		}
	}
	return "", loose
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
