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

func stepPackages(t ciTarget, lanes []ci.Lane) [][]string {
	var out [][]string
	for _, lane := range lanes {
		for _, inv := range lane.Invocations {
			for _, run := range t.route(inv) {
				out = append(out, run.inv.Packages)
			}
		}
	}
	return out
}

func clearNoCutExits(rec *ci.Record, steps [][]string, parsed ci.Stream, passed []string) {
	cleared := map[string]bool{}
	for _, u := range passed {
		pkg, _, _ := strings.Cut(u, " ")
		for _, r := range parsed.Packages {
			if r.Name == pkg && r.Result == "pass" {
				cleared[pkg] = true
			}
		}
	}
	for k, pkgs := range steps {
		if k < len(rec.ExitCodes) && rec.ExitCodes[k] != 0 && len(pkgs) > 0 && !slices.ContainsFunc(pkgs, func(p string) bool { return !cleared[p] }) {
			rec.ExitCodes[k] = 0
		}
	}
}
