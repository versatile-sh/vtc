package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
)

type earlierAttempt struct {
	dir    string
	passed spec.Results
	times  timing.File
}

func readEarlier(ctx context.Context, env Env, arg, out string, plan spec.Plan, rec *spec.Record) (before earlierAttempt, note string, err error) {
	dir := specRecordDir(env, arg)
	there, err := os.Stat(dir)
	if here, outErr := os.Stat(out); err == nil && outErr == nil && os.SameFile(there, here) {
		return before, "", badUsage(fmt.Sprintf("--earlier %s is the folder that this attempt writes to (fix: put the earlier record in another one, such as .vtc/earlier)", arg))
	}
	attempt, _ := env.lookup("GITHUB_RUN_ATTEMPT")
	rec.Attempt, _ = strconv.Atoi(attempt)
	rec.Attempt = max(rec.Attempt, 1)
	rec.Commit, rec.Tree = sourcesOf(ctx, env)
	if errors.Is(err, os.ErrNotExist) {
		return before, fmt.Sprintf("no record in %s, so the whole shard runs", arg), nil
	}
	in := readSpecRecord(env, arg)
	passed, why := plan.Earlier(rec.Plan, *rec, in)
	times, err := timing.Read(filepath.Join(dir, specTimesRecord))
	if why == "" && err != nil {
		why = fmt.Sprintf("its times cannot be read: %v (fix: keep every file of the record folder)", err)
	}
	if why != "" {
		return before, fmt.Sprintf("%s is not used, so the whole shard runs: %s", arg, why), nil
	}
	rec.Attempt = max(rec.Attempt, in.Record.Attempt+1)
	note = fmt.Sprintf("%d of %s passed in an earlier attempt and will not run again", len(passed.Specs), plural(len(plan.Shards[rec.Shard].Specs), "spec"))
	return earlierAttempt{dir: dir, passed: passed, times: times}, note, nil
}

func sourcesOf(ctx context.Context, env Env) (commit, tree string) {
	git, ok := env.Registry.Repo.Head(ctx, env.Dir)
	if !ok || (git.Dirty && git.Tree == "") {
		return "", ""
	}
	if git.Dirty {
		tree = git.Tree
	}
	return gitrepo.Commit(ctx, env.Dir), tree
}
