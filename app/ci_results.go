package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/ciresults"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/vxengine"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vxc/test/resultcache"
)

type shardResults struct {
	dir    string
	before ciresults.Snapshot
}

func (t ciTarget) keepsResults(withCover bool) bool {
	return !withCover && t.wrapper == nil && !pinnedToGo(t.step) && vxengine.Selected(t.environ) && !slices.Contains(strings.Fields(t.flags), "-count=1")
}

func restoreResults(t ciTarget, path string, withCover bool, stdout, stderr io.Writer) (*shardResults, error) {
	if path == "" {
		return &shardResults{}, nil
	}
	dir := vxengine.CacheDir(t.environ)
	if !t.keepsResults(withCover) || dir == "" {
		fmt.Fprintf(stderr, "vtc: warning: --results does nothing for task %q: only the vxtest engine replays results, without -count=1 and --cover\n", t.id)
		return &shardResults{}, nil
	}
	f, err := ciresults.Open(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintf(stdout, "results  none yet in %s\n", path)
	case err != nil:
		fmt.Fprintf(stderr, "vtc: warning: %v: its results are not used and the tests run\n", err)
	case f.Engine != engineVersion(t.environ):
		_ = f.Close()
		fmt.Fprintf(stdout, "results  those in %s are of another engine (%s) and are not used\n", path, f.Engine)
	default:
		defer f.Close()
		got, err := ciresults.Restore(f, dir)
		if err != nil {
			return nil, err
		}
		if got.Damaged > 0 {
			fmt.Fprintf(stderr, "vtc: warning: %s: %s damaged and left out, so their tests run\n", path, plural(got.Damaged, "result"))
		}
		fmt.Fprintf(stdout, "results  %s restored from %s\n", plural(got.Results, "result"), path)
	}
	before, err := ciresults.Look(dir)
	if err != nil {
		return nil, err
	}
	return &shardResults{dir: dir, before: before}, nil
}

func (s *shardResults) save(ctx context.Context, env Env, t ciTarget, rec *ci.Record, dir string) error {
	if s == nil || s.dir == "" || !rec.Passed {
		return nil
	}
	passed := map[string]bool{}
	for _, p := range rec.Packages {
		passed[p.Name] = p.Result == "pass" || p.Result == "skip"
	}
	found, err := ciresults.Collect(ciresults.Run{Dir: s.dir, Before: s.before, Passed: passed, At: env.Now().UTC(), Lookup: resultcache.Results{Root: t.repoRoot(ctx), Getenv: t.stepEnv}})
	if err != nil || len(found) == 0 {
		return err
	}
	rec.Results, err = ciresults.Save(filepath.Join(dir, ci.ResultsFile), engineVersion(t.environ), found)
	return err
}

const engineModule = "github.com/versatile-sh/vxc/test"

func engineVersion(environ []string) string {
	if bin := vxengine.Find(environ); bin != "" {
		return "vxtest " + digestFile(bin)
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || slices.ContainsFunc(info.Deps, func(d *debug.Module) bool { return d.Path == engineModule && d.Replace != nil }) {
		return "vtc " + executableDigest()
	}
	return engineModule + " " + port.ModuleVersion(engineModule)
}

func (t ciTarget) repoRoot(ctx context.Context) string {
	top, err := t.base.Run(ctx, t.dir, "git", "rev-parse", "--show-toplevel")
	root := strings.TrimSpace(string(top))
	if err != nil || root == "" {
		root = t.dir
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		return real
	}
	return root
}

func (t ciTarget) stepEnv(key string) (string, bool) {
	if key == "PWD" {
		abs, err := filepath.Abs(t.dir)
		return abs, err == nil
	}
	return lookupEnv(t.environ, key)
}

var sharedScopeEvents = []string{"pull_request_target", "workflow_run"}

func joinResults(env Env, plan ci.Plan, planID, path string, shards []shardFiles) (string, error) {
	if event, _ := lookupEnv(env.Environ, "GITHUB_EVENT_NAME"); slices.Contains(sharedScopeEvents, event) {
		return "", fmt.Errorf("not written: a %s run can hold the code of a foreign pull request and saves into the cache of the default branch", event)
	}
	previous, err := ciresults.Open(path)
	if err == nil {
		defer previous.Close()
	} else if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ciresults.ErrDamaged) {
		return "", err
	}
	recs := make([]ci.Record, len(shards))
	for i, s := range shards {
		recs[i] = s.rec
	}
	var files []*ciresults.File
	used := map[string]bool{}
	left := 0
	for _, i := range ci.Contributors(plan, planID, recs) {
		for _, p := range recs[i].Packages {
			used[p.Name] = true
		}
		if recs[i].Results == "" {
			continue
		}
		file := filepath.Join(shards[i].dir, ci.ResultsFile)
		if digestFile(file) != recs[i].Results {
			left++
			continue
		}
		f, err := ciresults.Open(file)
		if err != nil {
			left++
			continue
		}
		defer f.Close()
		files = append(files, f)
	}
	if previous == nil && len(files) == 0 {
		return "nothing to keep", nil
	}
	got, err := ciresults.Join(path, previous, files, used, env.Now().UTC(), ciresults.DefaultLimits)
	if err != nil {
		return "", err
	}
	note := fmt.Sprintf("%s, %d new, written to %s", plural(got.Results, "result"), got.New, path)
	if !got.Changed {
		note = fmt.Sprintf("%s, unchanged in %s", plural(got.Results, "result"), path)
	}
	if left > 0 {
		note += fmt.Sprintf("; the files of %s do not match their records and are left out", plural(left, "shard"))
	}
	return note, nil
}
