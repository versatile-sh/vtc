package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

type specShards struct {
	env     Env
	target  specTarget
	plan    spec.Plan
	id      string
	out     string
	earlier string
	picked  []int
	workers int
}

func pickShards(shards, workers string) (picked []int, atOnce int, err error) {
	if atOnce, err = strconv.Atoi(cmp.Or(workers, "1")); err != nil || atOnce < 1 {
		return nil, 0, badUsage("--workers takes how many shards run at once, at least 1 (fix: --workers 2)")
	}
	if shards == "" && workers != "" {
		return nil, atOnce, nil
	}
	for text := range strings.SplitSeq(shards, ",") {
		shard, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || shard < 0 {
			return nil, 0, badUsage("--shard takes the index of a shard, from 0, or several (fix: --shard 0 or --shard 0,1)")
		}
		if slices.Contains(picked, shard) {
			return nil, 0, badUsage(fmt.Sprintf("--shard %s names shard %d twice (fix: name each shard once)", shards, shard))
		}
		picked = append(picked, shard)
	}
	return picked, atOnce, nil
}

func (s *specShards) fit() error {
	if s.picked == nil {
		for i := range s.plan.Shards {
			s.picked = append(s.picked, i)
		}
	}
	if last := slices.Max(s.picked); last >= len(s.plan.Shards) {
		return badUsage(fmt.Sprintf("--shard %d: the plan has %s, from 0 (fix: --shard 0 to %d)", last, plural(len(s.plan.Shards), "shard"), len(s.plan.Shards)-1))
	}
	if s.workers == 1 {
		return nil
	}
	if s.plan.Splitter != spec.Cypress {
		return badUsage(fmt.Sprintf("task %q is split by: %s, and only shards of by: cypress run at once on one machine (fix: drop --workers, and use the workers of the test tool)", s.plan.Task, s.plan.Splitter))
	}
	if runtime.GOOS != "linux" {
		return badUsage("--workers runs several shards at once on Linux only; elsewhere every Cypress of a project builds its files in one folder of the user (fix: drop --workers, and run one shard on each machine)")
	}
	if s.target.opts.SetsPort() {
		return badUsage(fmt.Sprintf("task %q gives Cypress a --port in args, and two of them cannot share it (fix: take it out, so that each finds a free one, or drop --workers)", s.plan.Task))
	}
	if atOnce := min(s.workers, len(s.picked), math.MaxInt16); atOnce > 1 {
		s.target.atOnce = int16(atOnce)
	}
	return nil
}

func (s *specShards) names() string {
	names := make([]string, len(s.picked))
	for i, shard := range s.picked {
		names[i] = strconv.Itoa(shard)
	}
	return strings.Join(names, ", ")
}

func (s *specShards) all(ctx context.Context, stdout io.Writer) error {
	if len(s.picked) == 1 {
		return s.one(ctx, s.picked[0], cmp.Or(s.out, filepath.Join(specShardDir, s.names())), stdout)
	}
	var running sync.WaitGroup
	var telling sync.Mutex
	free, errs := make(chan struct{}, s.workers), make([]error, len(s.picked))
	for i, shard := range s.picked {
		free <- struct{}{}
		running.Go(func() {
			defer func() { <-free }()
			var told bytes.Buffer
			errs[i] = s.one(ctx, shard, filepath.Join(cmp.Or(s.out, specShardDir), strconv.Itoa(shard)), &told)
			telling.Lock()
			defer telling.Unlock()
			_, _ = told.WriteTo(stdout)
		})
	}
	running.Wait()
	var broken []error
	for i, err := range errs {
		if err != nil && !errors.Is(err, errFailed) {
			broken = append(broken, fmt.Errorf("shard %d: %w", s.picked[i], err))
		}
	}
	if len(broken) == 0 && slices.ContainsFunc(errs, func(err error) bool { return err != nil }) {
		return errFailed
	}
	return errors.Join(broken...)
}

func (s *specShards) one(ctx context.Context, shard int, out string, stdout io.Writer) error {
	dir, err := filepath.Abs(s.env.pwPath(out))
	if err != nil {
		return err
	}
	given := s.plan.Shards[shard].Specs
	rec := spec.Record{Schema: spec.RecordSchema, Plan: s.id, Run: s.plan.Run, Task: s.plan.Task, Splitter: s.plan.Splitter, Shard: shard, Of: len(s.plan.Shards),
		ListingDigest: s.plan.ListingDigest, Empty: len(given) == 0, Attempt: runAttempt(s.env)}
	var before earlierAttempt
	if s.earlier != "" {
		note := ""
		if before, note, err = readEarlier(ctx, s.env, s.earlier, dir, s.plan, &rec); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "earlier  %s\n", note)
	}
	if err := cleanSpecRecord(dir); err != nil {
		return err
	}
	got, err := specShard(ctx, s.env, s.target, s.plan, before, dir, &rec)
	if err != nil {
		return err
	}
	return tellSpecShard(stdout, dir, got, rec, len(given))
}
