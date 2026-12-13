package app

import (
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

func TestOversubscribeRaisesThePackageLimitOfAOneLaneShard(t *testing.T) {
	lanes := []ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a", "m/b"}}}}}
	oversubscribe(lanes, 1, 4, "")
	if got := lanes[0].Invocations[0].Command(""); !strings.Contains(got, "-p 8") {
		t.Fatalf("command %q lacks -p 8", got)
	}
}

func TestOversubscribeLeavesEveryOtherShapeAlone(t *testing.T) {
	cases := map[string]struct {
		lanes   []ci.Lane
		workers int
	}{
		"several workers": {[]ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}}}}}, 2},
		"several lanes":   {[]ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}}}}, {Invocations: []ci.Invocation{{Packages: []string{"m/b"}}}}}, 1},
		"a cut package":   {[]ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}, Run: "^TestA$"}}}}, 1},
		"a chosen p":      {[]ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}, P: 3}}}}, 1},
		"an empty shard":  {[]ci.Lane{{}}, 1},
		"no lane at all":  {nil, 1},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			before := make([]int, 0, len(c.lanes))
			for _, l := range c.lanes {
				if len(l.Invocations) > 0 {
					before = append(before, l.Invocations[0].P)
				}
			}
			oversubscribe(c.lanes, c.workers, 4, "")
			i := 0
			for _, l := range c.lanes {
				if len(l.Invocations) > 0 {
					if l.Invocations[0].P != before[i] {
						t.Fatalf("P changed from %d to %d", before[i], l.Invocations[0].P)
					}
					i++
				}
			}
		})
	}
}

func TestOversubscribedCommandKeepsAFlagsPackageLimit(t *testing.T) {
	lanes := []ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}}}}}
	oversubscribe(lanes, 1, 4, "")
	got := lanes[0].Invocations[0].Command("-count=1 -p 2")
	if strings.Contains(got, "-p 8") || !strings.Contains(got, "-p 2") {
		t.Fatalf("command %q must keep the flags' -p 2", got)
	}
}

func TestOversubscribeYieldsToAGoflagsPackageLimit(t *testing.T) {
	for _, goflags := range []string{"-p=2", "-mod=mod -p 3", "--p=1"} {
		lanes := []ci.Lane{{Invocations: []ci.Invocation{{Packages: []string{"m/a"}}}}}
		oversubscribe(lanes, 1, 4, goflags)
		if lanes[0].Invocations[0].P != 0 {
			t.Fatalf("GOFLAGS %q: P = %d, want it left to GOFLAGS", goflags, lanes[0].Invocations[0].P)
		}
	}
}
