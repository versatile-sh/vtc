package spec

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// MediaDir is the folder beside a results file that holds its media.
const MediaDir = "results-files"

// Earlier returns the results of in, an earlier attempt at the shard of now, cut to the specs that passed, or why they cannot stand for
// this attempt: they must be whole and of the same plan, shard and sources. Each spec names the attempt it passed in.
func (p Plan) Earlier(id string, now Record, in ShardInput) (Results, string) {
	rec := in.Record
	if in.Err != nil {
		return Results{}, in.Err.Error()
	}
	if why, _ := p.refuses(id, in, make([]bool, len(p.Shards))); why != "" {
		return Results{}, why
	}
	switch {
	case rec.Shard != now.Shard:
		return Results{}, fmt.Sprintf("it is shard %d and this is shard %d (fix: download what this shard left)", rec.Shard, now.Shard)
	case rec.Commit == "" || now.Commit == "":
		return Results{}, "the commit that it ran or the one of this tree is not known (fix: run vtc in a git checkout, and with --earlier in every attempt)"
	case rec.Commit != now.Commit:
		return Results{}, fmt.Sprintf("it ran the commit %s and this tree is at %s", rec.Commit, now.Commit)
	case rec.Tree != now.Tree:
		return Results{}, "it ran with other uncommitted changes than this tree has (fix: write the files that a job makes where git ignores them, such as .vtc)"
	}
	got, why := in.read()
	switch {
	case why != "":
		return Results{}, why
	case len(got.Problems) > 0:
		return Results{}, "it does not prove what it ran: " + got.Problems[0]
	case rec.ExitCode != 0 && !got.Failed():
		return Results{}, fmt.Sprintf("it exited %d and names no failed spec", rec.ExitCode)
	}
	got.NotRun, got.Specs = nil, slices.DeleteFunc(got.Specs, SpecResult.Failed)
	for i, s := range got.Specs {
		got.Specs[i].FromAttempt = cmp.Or(s.FromAttempt, max(rec.Attempt, 1))
	}
	return got, ""
}

// Join returns the results of a whole shard from those of the specs that ran in this attempt and passed, those of Earlier.
func (r Results) Join(passed Results) Results {
	if len(passed.Specs) == 0 {
		return r
	}
	if r.RunnerVersion != "" && passed.RunnerVersion != "" && r.RunnerVersion != passed.RunnerVersion {
		r.Problems = append(r.Problems, fmt.Sprintf("version %s of the runner ran in this attempt and version %s in the earlier one (fix: install from one lockfile in every attempt)", r.RunnerVersion, passed.RunnerVersion))
	}
	r.RunnerVersion, r.Browser, r.Pattern = cmp.Or(r.RunnerVersion, passed.RunnerVersion), cmp.Or(r.Browser, passed.Browser), cmp.Or(r.Pattern, passed.Pattern)
	ran := r.Paths()
	again := func(s SpecResult) bool { return slices.Contains(ran, s.Path) }
	r.Specs = sortedSpecs(slices.Concat(r.Specs, slices.DeleteFunc(slices.Clone(passed.Specs), again)))
	return r
}

// CopyMedia copies the media of specs that Earlier returned from the record folder from to the one at to, into a folder for each attempt,
// so none takes the place of one of this attempt, and returns the results with the new paths; media with no file is left out.
func (r Results) CopyMedia(from, to string) (Results, error) {
	if len(r.Specs) == 0 {
		return r, nil
	}
	src, err := os.OpenRoot(from)
	if err != nil {
		return r, err
	}
	defer src.Close()
	dst, err := os.OpenRoot(to)
	if err != nil {
		return r, err
	}
	defer dst.Close()
	r.Specs = slices.Clone(r.Specs)
	for i := range r.Specs {
		s := &r.Specs[i]
		if s.Video, err = copyMedia(src, dst, s.FromAttempt, s.Video); err != nil {
			return r, err
		}
		var kept []Screenshot
		for _, shot := range s.Screenshots {
			if shot.Path, err = copyMedia(src, dst, s.FromAttempt, shot.Path); err != nil {
				return r, err
			}
			if shot.Path != "" {
				kept = append(kept, shot)
			}
		}
		s.Screenshots = kept
	}
	return r, nil
}

func copyMedia(src, dst *os.Root, attempt int, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	name = path.Clean(name)
	if info, err := src.Lstat(filepath.FromSlash(name)); err != nil || !info.Mode().IsRegular() {
		return "", nil
	}
	in, err := src.Open(filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	defer in.Close()
	dir := fmt.Sprintf("%s/attempt-%d/", MediaDir, attempt)
	to := dir + strings.TrimPrefix(strings.TrimPrefix(name, dir), MediaDir+"/")
	if err := dst.MkdirAll(filepath.FromSlash(path.Dir(to)), 0o750); err != nil {
		return "", err
	}
	out, err := dst.OpenFile(filepath.FromSlash(to), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	return to, errors.Join(err, out.Close())
}
