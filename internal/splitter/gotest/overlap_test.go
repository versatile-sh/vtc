package gotest_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

func TestOverlapReachesTheEngineOnlyWhenAskedFor(t *testing.T) {
	with := gotest.EngineWord + " " + gotest.OverlapWord + " "
	for name, c := range map[string]struct {
		option string
		flag   bool
		engine func() bool
		word   bool
		note   bool
	}{
		"not asked":           {engine: onHand},
		"overlap: false":      {option: "false", engine: onHand},
		"overlap: true":       {option: "true", engine: onHand, word: true},
		"--overlap":           {flag: true, engine: onHand, word: true},
		"without the engine":  {option: "true", engine: missing, note: true},
		"flag without engine": {flag: true, engine: missing, note: true},
	} {
		t.Run(name, func(t *testing.T) {
			s := step(port.Split{Target: 2 * time.Minute})
			if c.option != "" {
				s.Split.Options["overlap"] = []string{c.option}
			}
			req := port.SplitRequest{Step: s, Root: "/repo", Fallback: 3, Overlap: c.flag}
			sp := gotest.Splitter{Runner: runner(), Self: "/opt/vtc", Vxtest: c.engine}
			p, err := sp.Plan(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			for _, cmd := range commands(p) {
				if strings.Contains(cmd, with) != c.word {
					t.Fatalf("command %q, want %q in it: %v", cmd, with, c.word)
				}
			}
			if strings.Contains(p.Note, "overlap does nothing here") != c.note {
				t.Fatalf("note %q, want it to say that overlap does nothing: %v", p.Note, c.note)
			}
			if whole, err := sp.Whole(s); err != nil || strings.Contains(whole[0], gotest.OverlapWord) {
				t.Fatalf("the reference run %q (%v) must not overlap", whole, err)
			}
		})
	}
}

func TestOverlapIsRefusedWhereTheEngineCannotRun(t *testing.T) {
	for name, opts := range map[string]map[string][]string{
		"a value":     {"overlap": {"4"}},
		"engine: go":  {"overlap": {"true"}, "engine": {"go"}},
		"binaries":    {"overlap": {"true"}, "binaries": {"reuse"}},
		"with binary": {"overlap": {"true"}, "binaries": {"build"}},
	} {
		s := step(port.Split{Target: time.Minute})
		for k, v := range opts {
			s.Split.Options[k] = v
		}
		if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "overlap") {
			t.Errorf("%s: err %v, want it refused", name, err)
		}
	}
}

func TestReadNamesTheTestsThatPassedOnlyWithoutExtraPackages(t *testing.T) {
	line := "vxtest: flaky: TestA/sub_b failed beside waiting packages and passed without them"
	stream := `{"Action":"start","Package":"m/a"}` + "\n" +
		`{"Action":"output","Package":"m/a","Output":"` + line + `\n"}` + "\n" +
		`{"Action":"output","Package":"m/a","Test":"TestA","Output":"vxtest: flaky: TestB failed beside waiting packages and passed without them\n"}` + "\n" +
		`{"Action":"pass","Package":"m/a","Test":"TestA","Elapsed":0.1}` + "\n" +
		`{"Action":"pass","Package":"m/a","Elapsed":0.2}` + "\n"
	var log strings.Builder
	got, err := gotest.Splitter{}.Read(strings.NewReader(stream), &log)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Flaky) != 1 || got.Flaky[0].Name != "m/a.TestA/sub_b" || got.Flaky[0].Package != "m/a" || !strings.Contains(got.Flaky[0].Result, "beside waiting packages") {
		t.Fatalf("flaky %+v, want the one test the runner named, not what a test printed", got.Flaky)
	}
	cut, err := gotest.Splitter{}.Read(strings.NewReader(`{"Action":"output","Package":"m/c","Output":"vxtest: flaky: TestC failed with its package split and passed with it whole\n"}`+"\n"+
		`{"Action":"output","Package":"m/d","Output":"vxtest: flaky: the package failed with its package split and passed with it whole\n"}`+"\n"), nil)
	if err != nil || len(cut.Flaky) != 2 || cut.Flaky[0].Name != "m/c.TestC" || cut.Flaky[1].Name != "m/d" || !strings.Contains(cut.Flaky[0].Result, "not cut again") {
		t.Fatalf("flaky %+v (%v), want the test of one package that was cut and the name of the other", cut.Flaky, err)
	}
	if !strings.Contains(log.String(), line) || len(got.Tests) != 1 || len(got.Packages) != 1 {
		t.Fatalf("log %q, tests %v, packages %v", log.String(), got.Tests, got.Packages)
	}
}
