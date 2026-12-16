package ci

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/timing"
)

// Apart is a cut package whose part failed on shard, in step Step: it runs once more, whole, and that run counts.
type Apart struct {
	Step    int
	Package string
	planned []string
}

// FailedApart returns the failed parts of the packages p cut by test that shard ran, from each step's own stream and exit
// code. A package some test of which is cut by subtest is left out, and so is a step that did not end by itself.
func FailedApart(p Plan, shard int, streams [][]byte, exits []int) []Apart {
	if !p.WholeTests || p.Selection != nil || len(streams) != len(exits) {
		return nil
	}
	want := p.Expected(shard)
	var out []Apart
	for k, code := range exits {
		if code != 1 || len(streams[k]) == 0 {
			continue
		}
		st, err := ReadStream(streams[k])
		if err != nil || len(st.Packages) != 1 || st.Packages[0].Result != "fail" {
			continue
		}
		pkg := st.Packages[0].Name
		if !slices.Contains(p.Cut, pkg) || len(p.Subtests[pkg]) > 0 || len(want[pkg]) == 0 {
			continue
		}
		out = append(out, Apart{Step: k, Package: pkg, planned: want[pkg]})
	}
	return out
}

// Together returns the events of whole, a run of the whole package, for the tests this shard planned, and whether that run
// passed and ran each of them; when it did, they stand for the failed part.
func (a Apart) Together(whole []byte, exits []int) ([]byte, bool) {
	st, err := ReadStream(whole)
	if err != nil || len(st.Died) > 0 || len(st.Failed) > 0 || st.packageResult(a.Package) != "pass" || slices.ContainsFunc(exits, func(c int) bool { return c != 0 }) {
		return nil, false
	}
	ran := testNames(st.Tests[a.Package])
	if slices.ContainsFunc(a.planned, func(t string) bool { return !ran[t] }) {
		return nil, false
	}
	var out bytes.Buffer
	for line := range bytes.Lines(whole) {
		var e event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if top, _, _ := strings.Cut(e.Test, "/"); e.Test == "" || slices.Contains(a.planned, top) {
			out.Write(line)
		}
	}
	return out.Bytes(), true
}

// KeepWhole records that the tests of pkgs need each other, so ShardTimes marks each package as one no plan cuts again.
func (s *Stream) KeepWhole(pkgs []string) {
	s.noCut = append(s.noCut, pkgs...)
}

func (l layouter) keepWhole(pkg string) bool {
	unit := l.in.Times.Units[pkg]
	return unit.NoCut || (len(unit.Samples) > 0 && !slices.ContainsFunc(unit.Samples, func(s timing.Sample) bool { return s.Pass })) || l.named(pkg)
}
