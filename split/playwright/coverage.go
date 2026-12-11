package playwright

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/playwright/cover"
)

// Coverage is a coverage map that may narrow a selection, and the files changed since the run that made it, relative to Root.
type Coverage struct {
	Map     cover.Map
	Root    string
	Changed []string
}

// Facts digests what a run's result depends on besides the files: the Playwright and Node versions, this machine's OS and architecture,
// the arguments of the step and its environment.
func (t *Tests) Facts(ctx context.Context, dir string, args []string, env map[string]string) (string, error) {
	version, err := t.Installed(ctx, dir)
	if err != nil {
		return "", err
	}
	node, err := t.Runtime(ctx, dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s/%s\x00%q\x00", version, node, runtime.GOOS, runtime.GOARCH, args)
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%s\x00", k, env[k])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// OpenCoverage loads the map of step from state and makes it usable: it must have been recorded on a commit this tree descends from,
// with the same facts. Otherwise it returns nil and the reason, and the selection falls back to what it does without coverage.
func OpenCoverage(ctx context.Context, repo port.Repo, root, state, step, facts string) (*Coverage, string) {
	m, ok, err := cover.Read(cover.Path(state, step))
	switch {
	case err != nil:
		return nil, "the coverage map is unreadable: " + err.Error()
	case !ok:
		return nil, "no coverage has been recorded for " + step
	case m.Facts != facts:
		return nil, "the Playwright or Node version, the arguments or the environment changed since coverage was recorded"
	}
	ch, err := repo.Changes(ctx, root, m.Commit)
	switch {
	case err != nil:
		return nil, "the changes since the coverage commit are unknown: " + err.Error()
	case ch.Unknown != "":
		return nil, "the changes since the coverage commit are unknown: " + ch.Unknown
	case m.Commit == "" || !strings.HasPrefix(ch.Base, m.Commit):
		return nil, "coverage was recorded on a commit this tree does not descend from"
	}
	changed := slices.Clone(m.Dirty)
	for _, f := range ch.Files {
		if f != ".shinsoku" && !strings.HasPrefix(f, ".shinsoku/") && !slices.Contains(changed, f) {
			changed = append(changed, f)
		}
	}
	return &Coverage{Map: m, Root: root, Changed: changed}, ""
}

func (c *Coverage) rel(abs string) (string, bool) {
	r, err := filepath.Rel(c.Root, abs)
	if err != nil || strings.HasPrefix(r, "..") {
		return "", false
	}
	return filepath.ToSlash(r), true
}

func (c *Coverage) abs(rel []string) []string {
	out := make([]string, len(rel))
	for i, f := range rel {
		out[i] = filepath.Join(c.Root, filepath.FromSlash(f))
	}
	return out
}

func (c *Coverage) relative(abs []string) []string {
	out := make([]string, 0, len(abs))
	for _, f := range abs {
		if r, ok := c.rel(f); ok {
			out = append(out, r)
		}
	}
	return out
}

func (c *Coverage) appFiles(app []string) []string {
	since := make(map[string]bool, len(c.Changed))
	for _, f := range c.Changed {
		since[f] = true
	}
	var out []string
	for _, f := range app {
		if r, ok := c.rel(f); ok && since[r] {
			out = append(out, f)
		}
	}
	return out
}
