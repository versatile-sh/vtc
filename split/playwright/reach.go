package playwright

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type reachConfig struct {
	config   string
	setup    []string
	testDirs []string
	needed   map[string]bool
}

var scriptExts = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// Reach is what a change reaches in a suite: All with the Reason, or the Listing of the tests it reaches, maybe none.
type Reach struct {
	All     bool
	Reason  string
	Listing Listing
}

// Reached lists the tests a change since base reaches through the import graph of Playwright's --only-changed, from the absolute changed paths.
// It answers All when it cannot be sure: no base, the config or a global setup changed, a file is no script or lies outside every test directory, or a reached test is a dependency of another project.
func (t *Tests) Reached(ctx context.Context, dir string, args []string, base string, changed []string) (Reach, error) {
	if base == "" {
		return Reach{All: true, Reason: "no base revision to compare with"}, nil
	}
	l, err := t.ListChanged(ctx, dir, args, base)
	if err != nil {
		return Reach{}, err
	}
	if why := l.reach.unsure(changed); why != "" {
		return Reach{All: true, Reason: why}, nil
	}
	if i := slices.IndexFunc(l.Tests, func(test Test) bool { return l.reach.needed[test.Project] }); i >= 0 {
		return Reach{All: true, Reason: fmt.Sprintf("%s belongs to project %s, which other projects depend on", l.Tests[i].ID, l.Tests[i].Project)}, nil
	}
	return Reach{Listing: l}, nil
}

func (c reachConfig) unsure(changed []string) string {
	for _, f := range changed {
		f = filepath.Clean(f)
		switch {
		case c.config == "":
			return "the listing does not name its config file"
		case f == filepath.Clean(c.config):
			return fmt.Sprintf("the config %s changed", f)
		case slices.ContainsFunc(c.setup, func(s string) bool { return filepath.Clean(s) == f }):
			return fmt.Sprintf("the global setup or teardown %s changed", f)
		case !slices.Contains(scriptExts, strings.ToLower(filepath.Ext(f))):
			return fmt.Sprintf("%s is not a script, so no import reaches it", f)
		case !slices.ContainsFunc(c.testDirs, func(d string) bool { return inside(d, f) }):
			return fmt.Sprintf("%s lies outside the test directories", f)
		}
	}
	return ""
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
