package gotest

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/gotest"
)

const allReplayedNote = "go test replayed every package from its cache in the last run, so it runs as one go test; go still decides what runs"

// Replayed returns the packages go test replayed whole from its cache in a passing run of every package of req, and All
// when that was every package; a package cut by test, or one that ran, is not replayed whole.
func (Splitter) Replayed(req port.SplitRequest, ran []port.ShardResults) (port.Replayed, bool) {
	if len(req.Only) > 0 || len(req.OnlyTests) > 0 {
		return port.Replayed{}, false
	}
	seen := map[string]bool{}
	for _, r := range ran {
		for _, p := range r.Packages {
			whole := (p.Cached || p.Result == PackageNoTests) && !slices.Contains(req.Cut, p.Name)
			if old, ok := seen[p.Name]; ok {
				whole = whole && old
			}
			seen[p.Name] = whole
		}
	}
	if len(seen) == 0 {
		return port.Replayed{}, false
	}
	out := port.Replayed{All: true}
	for _, name := range slices.Sorted(maps.Keys(seen)) {
		if !seen[name] {
			out.All = false
			continue
		}
		out.Units = append(out.Units, name)
	}
	return out, true
}

func replayable(o options, req port.SplitRequest, goflags string) bool {
	if o.reuse || o.wrapper || len(req.Only) > 0 || len(req.OnlyTests) > 0 || countOne(o.flags) {
		return false
	}
	fields, err := gotest.SplitQuoted(goflags)
	return err == nil && lastValue(fields, "count") == ""
}

func replayedSplit(o options, req port.SplitRequest, goflags string, pkgs []string) (cached, rest []string) {
	if len(req.Replayed.Units) == 0 || !replayable(o, req, goflags) {
		return nil, pkgs
	}
	replayed := make(map[string]bool, len(req.Replayed.Units))
	for _, u := range req.Replayed.Units {
		replayed[u] = true
	}
	for _, p := range pkgs {
		if replayed[p] {
			cached = append(cached, p)
			continue
		}
		rest = append(rest, p)
	}
	return cached, rest
}

func replayedNote(n int) string {
	return fmt.Sprintf("%s replayed from go's test cache in the last run, run together in one go test", plural(n, "package"))
}

func without(prev [][]string, drop []string) [][]string {
	var out [][]string
	for _, units := range prev {
		kept := slices.DeleteFunc(slices.Clone(units), func(u string) bool {
			pkg, _, _ := strings.Cut(u, " ")
			return slices.Contains(drop, pkg)
		})
		if len(kept) > 0 {
			out = append(out, kept)
		}
	}
	return out
}

func together(o options, inner gotest.Plan, cached []string, times gotest.Times) gotest.Plan {
	loads := make([]time.Duration, max(inner.Bins, len(inner.Shards)))
	for i, sh := range inner.Shards {
		loads[slot(inner, i)] += sh.Cost
	}
	at := -1
	for i, sh := range inner.Shards {
		if sh.Tests == nil && (at < 0 || loads[slot(inner, i)] < loads[slot(inner, at)]) {
			at = i
		}
	}
	inner.Shards = slices.Clone(inner.Shards)
	if at < 0 {
		inner.Shards = append(inner.Shards, gotest.Shard{Bin: lightest(loads[:inner.Bins])})
		at = len(inner.Shards) - 1
	}
	sh := &inner.Shards[at]
	sh.Packages = slices.Concat(sh.Packages, cached)
	sh.Cost += recorded(cached, times)
	sh.Command = command(o.template, strings.TrimSpace("-json "+o.flags), sh.Packages) + resultsRedirect
	inner.Listing.Packages = slices.Concat(inner.Listing.Packages, cached)
	return inner
}

func slot(p gotest.Plan, i int) int {
	if p.Bins == 0 {
		return i
	}
	return p.Shards[i].Bin
}

func lightest(loads []time.Duration) int {
	if len(loads) == 0 {
		return 0
	}
	return slices.Index(loads, slices.Min(loads))
}
