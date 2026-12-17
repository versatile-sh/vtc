package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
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

func wholeTest(ctx context.Context, env Env, t ciTarget, pkg, test string, shard int, out string) (parsed ci.Stream, clean bool, err error) {
	tmp, err := os.MkdirTemp(env.temp(), "vtc-nocut-")
	if err != nil {
		return ci.Stream{}, false, err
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
		return ci.Stream{}, false, err
	}
	if err := writeFile(out+".json", stream); err != nil {
		return ci.Stream{}, false, err
	}
	if len(log) > 0 {
		if err := writeFile(out+".log", log); err != nil {
			return ci.Stream{}, false, err
		}
	}
	parsed, err = ci.ReadStream(stream)
	return parsed, err == nil && !slices.ContainsFunc(scratch.ExitCodes, func(c int) bool { return c != 0 }), err
}

func confirmGone(ctx context.Context, env Env, t ciTarget, plan ci.Plan, rec ci.Record, dir string, stderr io.Writer) ([]string, error) {
	var gone []string
	vanished := ci.Vanished(plan, rec.Shard, rec)
	for i, unit := range slices.Sorted(maps.Keys(vanished)) {
		pkg, test, _ := strings.Cut(unit, " ")
		out := filepath.Join(dir, fmt.Sprintf("nocut-gone-%d", i))
		parsed, clean, err := wholeTest(ctx, env, t, pkg, test, rec.Shard, out)
		if err != nil {
			return nil, err
		}
		verdict := "its run does not show that they are gone, so the check will fail"
		if names, ok := parsed.Confirm(plan, pkg, test, vanished[unit]); ok && clean {
			gone = append(gone, names...)
			verdict = "it passes and has none of them, so they were renamed or removed"
		}
		fmt.Fprintf(stderr, "vtc: shard %d: none of the subtests planned for %s ran (%s); ran the test whole (%s.json): %s\n", rec.Shard, unit, strings.Join(vanished[unit], ", "), out, verdict)
	}
	return gone, nil
}

func rerunWhole(ctx context.Context, env Env, t ciTarget, units []string, dir string, shard int, stderr io.Writer) ([]string, error) {
	var passed []string
	for i, u := range units {
		pkg, test, _ := strings.Cut(u, " ")
		parsed, clean, err := wholeTest(ctx, env, t, pkg, test, shard, filepath.Join(dir, fmt.Sprintf("nocut-%d", i)))
		if err != nil {
			return nil, err
		}
		ok := clean && parsed.WholePassed(pkg, test)
		verdict := "it fails whole too, so the failure stands"
		if ok {
			passed = append(passed, u)
			verdict = "it passes whole, so the cut was the cause"
		}
		fmt.Fprintf(stderr, "vtc: shard %d: %s failed with no failing subtest under it; reran it whole (%s): %s\n", shard, u, filepath.Join(dir, fmt.Sprintf("nocut-%d.json", i)), verdict)
	}
	return passed, nil
}
