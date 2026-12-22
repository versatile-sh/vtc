package app

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

func runAttempt(env Env) int {
	text, _ := env.lookup("GITHUB_RUN_ATTEMPT")
	n, _ := strconv.Atoi(text)
	return max(n, 0)
}

func readEarlier(ctx context.Context, env Env, arg, out string, plan spec.Plan, rec *spec.Record) (before earlierAttempt, note string, err error) {
	last, end := lastCall(ctx)
	defer end()
	rec.Attempt = max(rec.Attempt, 1)
	if rec.Commit, rec.Tree = sourcesOf(last, env); rec.Commit == "" && last.Err() != nil {
		return before, "", fmt.Errorf("the shard was cancelled before git named its commit, so it leaves no record and the one in %s still counts: %w", arg, last.Err())
	}
	in, ok := lastRecord(env, arg, rec.Shard)
	if !ok {
		return before, fmt.Sprintf("no record in %s, so the whole shard runs", arg), nil
	}
	dir := specRecordDir(env, in.Name)
	there, err := os.Stat(dir)
	if err != nil {
		return before, "", onDisk(err)
	}
	if here, err := os.Stat(out); err == nil && os.SameFile(there, here) {
		return before, "", badUsage(fmt.Sprintf("--earlier %s is the folder that this attempt writes to (fix: put the earlier record in another one, such as .vtc/earlier)", in.Name))
	}
	if in.Record.Shard == rec.Shard {
		rec.Attempt = max(rec.Attempt, in.Record.Attempt+1)
	}
	passed, why := plan.Earlier(rec.Plan, *rec, in)
	times, err := timing.Read(filepath.Join(dir, specTimesRecord))
	if why == "" && err != nil {
		why = fmt.Sprintf("its times cannot be read: %v (fix: keep every file of the record folder)", err)
	}
	if why != "" {
		return before, fmt.Sprintf("%s is not used, so the whole shard runs: %s", in.Name, why), nil
	}
	note = fmt.Sprintf("%d of %s passed in an earlier attempt and will not run again", len(passed.Specs), plural(len(plan.Shards[rec.Shard].Specs), "spec"))
	return earlierAttempt{dir: dir, passed: passed, times: times}, note, nil
}

func lastRecord(env Env, arg string, shard int) (spec.ShardInput, bool) {
	dirs := []string{arg}
	inside, _ := os.ReadDir(specRecordDir(env, arg))
	for _, e := range inside {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(arg, e.Name()))
		}
	}
	dirs = slices.DeleteFunc(dirs, func(dir string) bool {
		_, err := os.Stat(filepath.Join(specRecordDir(env, dir), specRecordFile))
		return err != nil
	})
	if len(dirs) == 0 {
		return spec.ShardInput{}, false
	}
	found := make([]spec.ShardInput, len(dirs))
	for i, dir := range dirs {
		found[i] = readSpecRecord(env, dir)
	}
	rank := func(in spec.ShardInput) int {
		switch {
		case in.Err != nil:
			return -2
		case in.Record.Shard != shard:
			return -1
		}
		return in.Record.Attempt
	}
	return slices.MaxFunc(found, func(a, b spec.ShardInput) int { return cmp.Compare(rank(a), rank(b)) }), true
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
