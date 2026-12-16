package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func rerunTogether(ctx context.Context, env Env, t ciTarget, apart []ci.Apart, rec *ci.Record, parts []string, dir string, stderr io.Writer) ([]string, error) {
	var passed []string
	for i, a := range apart {
		ok, err := func() (bool, error) {
			tmp, err := os.MkdirTemp(env.temp(), "vtc-nocut-")
			if err != nil {
				return false, err
			}
			defer os.RemoveAll(tmp)
			if err := writeFile(filepath.Join(dir, fmt.Sprintf("nocut-part-%d.json", i)), rec.StepStreams[a.Step]); err != nil {
				return false, err
			}
			var scratch ci.Record
			stream, cover, err := runShard(ctx, env, t, []ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{a.Package}}}}}, tmp, rec.Shard, rec.Cover, &scratch, nil)
			if err != nil {
				return false, err
			}
			if err := writeFile(filepath.Join(dir, fmt.Sprintf("nocut-whole-%d.json", i)), stream); err != nil {
				return false, err
			}
			events, ok := a.Together(stream, scratch.ExitCodes)
			if !ok {
				return false, nil
			}
			if rec.Cover && a.Step < len(parts) && len(cover) == 1 {
				profile, err := os.ReadFile(filepath.Clean(cover[0]))
				if err != nil {
					return false, err
				}
				if err := writeFile(parts[a.Step], profile); err != nil {
					return false, err
				}
			}
			rec.StepStreams[a.Step], rec.ExitCodes[a.Step] = events, 0
			return true, nil
		}()
		if err != nil {
			return nil, err
		}
		verdict := "it fails whole too, so the failure stands"
		if ok {
			passed = append(passed, a.Package)
			verdict = "it passes whole, so its tests need each other: the whole run counts, and no later plan cuts it"
		}
		fmt.Fprintf(stderr, "vtc: shard %d: the part of %s failed; ran the package whole (%s): %s\n", rec.Shard, a.Package, filepath.Join(dir, fmt.Sprintf("nocut-whole-%d.json", i)), verdict)
	}
	return passed, nil
}

func rerunWhole(ctx context.Context, env Env, t ciTarget, units []string, dir string, shard int, stderr io.Writer) ([]string, error) {
	var passed []string
	for i, u := range units {
		pkg, test, _ := strings.Cut(u, " ")
		tmp, err := os.MkdirTemp(env.temp(), "vtc-nocut-")
		if err != nil {
			return nil, err
		}
		var scratch ci.Record
		inv := ci.Invocation{Packages: []string{pkg}, Run: gotest.RunPattern([]string{test})}
		stream, _, err := runShard(ctx, env, t, []ci.Lane{{Invocations: []ci.Invocation{inv}}}, tmp, shard, false, &scratch, nil)
		var log []byte
		if err == nil {
			log, err = os.ReadFile(filepath.Clean(filepath.Join(tmp, ci.LogFile)))
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		if rmErr := os.RemoveAll(tmp); err == nil {
			err = rmErr
		}
		if err != nil {
			return nil, err
		}
		if err := writeFile(filepath.Join(dir, fmt.Sprintf("nocut-%d.json", i)), stream); err != nil {
			return nil, err
		}
		if len(log) > 0 {
			if err := writeFile(filepath.Join(dir, fmt.Sprintf("nocut-%d.log", i)), log); err != nil {
				return nil, err
			}
		}
		parsed, err := ci.ReadStream(stream)
		if err != nil {
			return nil, err
		}
		ok := !slices.ContainsFunc(scratch.ExitCodes, func(c int) bool { return c != 0 }) && parsed.WholePassed(pkg, test)
		verdict := "it fails whole too, so the failure stands"
		if ok {
			passed = append(passed, u)
			verdict = "it passes whole, so the cut was the cause"
		}
		fmt.Fprintf(stderr, "vtc: shard %d: %s failed with no failing subtest under it; reran it whole (%s): %s\n", shard, u, filepath.Join(dir, fmt.Sprintf("nocut-%d.json", i)), verdict)
	}
	return passed, nil
}
