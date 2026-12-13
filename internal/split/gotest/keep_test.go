package gotest_test

import (
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func noisyInput(r *rand.Rand, previous [][]string) gotest.AssignInput {
	j := func() time.Duration { return ms(400 + r.IntN(40)) }
	return gotest.AssignInput{
		Packages: []string{"m/a", "m/b"},
		Tests:    map[string][]string{"m/a": {"TestA1", "TestA2", "TestA3"}},
		Times: gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{
			"m/a": {"TestA1": j(), "TestA2": j(), "TestA3": j()}, "m/b": {"TestB": j()}}},
		Count: 2, Overhead: time.Millisecond, Previous: previous,
	}
}

func layoutOf(a gotest.Assignment) [][]string {
	var out [][]string
	for _, b := range a.Bins {
		if len(b.Units) > 0 {
			out = append(out, b.Units)
		}
	}
	return out
}

func TestAssignKeepsThePreviousLayoutWhenTimesMoveWithinNoise(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	first, err := gotest.Assign(noisyInput(r, nil))
	if err != nil {
		t.Fatal(err)
	}
	previous := layoutOf(first)
	if len(first.Cut) != 1 {
		t.Fatalf("cut %v, want m/a cut", first.Cut)
	}
	var moved bool
	for trial := range 100 {
		fresh, err := gotest.Assign(noisyInput(rand.New(rand.NewPCG(uint64(trial), 3)), nil))
		if err != nil {
			t.Fatal(err)
		}
		moved = moved || !reflect.DeepEqual(layoutOf(fresh), previous)
		in := noisyInput(rand.New(rand.NewPCG(uint64(trial), 3)), previous)
		kept, err := gotest.Assign(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := layoutOf(kept); !reflect.DeepEqual(got, previous) {
			t.Fatalf("trial %d: times within noise changed the layout\n%q\n%q", trial, previous, got)
		}
		everyUnitOnce(t, in, kept)
	}
	if !moved {
		t.Fatal("no trial would have re-cut without the previous layout, so the test proves nothing")
	}
}

func TestAssignReplansWhenThePreviousLayoutIsFarFromTheBest(t *testing.T) {
	previous := [][]string{{"m/a TestA1", "m/a TestA2", "m/b"}, {"m/a TestA3"}}
	in := gotest.AssignInput{
		Packages: []string{"m/a", "m/b"},
		Tests:    map[string][]string{"m/a": {"TestA1", "TestA2", "TestA3"}},
		Times: gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{
			"m/a": {"TestA1": ms(400), "TestA2": ms(400), "TestA3": ms(400)}, "m/b": {"TestB": ms(400)}}},
		Count: 2, Overhead: time.Millisecond, Previous: previous,
	}
	a, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(layoutOf(a), previous) || a.Method == "kept" {
		t.Fatalf("a layout 50%% slower than the best was kept: %q", layoutOf(a))
	}
	everyUnitOnce(t, in, a)
}

func TestAssignIgnoresAPreviousLayoutThatNoLongerCoversTheListing(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 9))
	base := noisyInput(r, nil)
	cases := map[string][][]string{
		"a test gone":          {{"m/a TestA1", "m/a TestGone"}, {"m/a TestA2", "m/a TestA3", "m/b"}},
		"a test missing":       {{"m/a TestA1"}, {"m/a TestA2", "m/b"}},
		"a package gone":       {{"m/a TestA1", "m/old"}, {"m/a TestA2", "m/a TestA3", "m/b"}},
		"a package missing":    {{"m/a TestA1", "m/a TestA2"}, {"m/a TestA3"}},
		"a unit twice":         {{"m/a TestA1", "m/b"}, {"m/a TestA2", "m/a TestA3", "m/b"}},
		"whole and cut":        {{"m/a", "m/a TestA1"}, {"m/a TestA2", "m/a TestA3", "m/b"}},
		"more bins than asked": {{"m/a TestA1"}, {"m/a TestA2"}, {"m/a TestA3", "m/b"}},
	}
	for name, previous := range cases {
		t.Run(name, func(t *testing.T) {
			in := base
			in.Previous = previous
			got, err := gotest.Assign(in)
			if err != nil {
				t.Fatal(err)
			}
			want, err := gotest.Assign(base)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(layoutOf(got), layoutOf(want)) || got.Method == "kept" {
				t.Fatalf("an invalid previous layout changed the plan: %q, want %q", layoutOf(got), layoutOf(want))
			}
			everyUnitOnce(t, in, got)
		})
	}
}
