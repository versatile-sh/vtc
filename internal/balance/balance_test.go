package balance_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
)

func known(id string, d time.Duration) balance.Unit {
	return balance.Unit{ID: id, Cost: d, Known: true}
}

func unknown(id string) balance.Unit {
	return balance.Unit{ID: id}
}

func mustSplit(t *testing.T, units []balance.Unit, opts balance.Options) balance.Result {
	t.Helper()
	r, err := balance.Split(units, opts)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if err := balance.Verify(units, r.Shards); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return r
}

func generate(rng *rand.Rand, n int) []balance.Unit {
	units := make([]balance.Unit, n)
	for i := range units {
		id := fmt.Sprintf("u%03d", i)
		switch rng.IntN(5) {
		case 0:
			units[i] = unknown(id)
		case 1, 2:
			units[i] = known(id, time.Duration(rng.IntN(4))*time.Second)
		default:
			units[i] = known(id, time.Duration(rng.IntN(300))*time.Second)
		}
	}
	return units
}

func shuffled(rng *rand.Rand, units []balance.Unit) []balance.Unit {
	out := slices.Clone(units)
	rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func TestSplitIsDeterministicUnderShuffle(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for round := range 50 {
		units := generate(rng, 1+rng.IntN(120))
		for _, opts := range []balance.Options{{Target: 90 * time.Second}, {Count: 1 + rng.IntN(9)}} {
			want := mustSplit(t, units, opts)
			for range 5 {
				got := mustSplit(t, shuffled(rng, units), opts)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("round %d %+v: result changed with input order\n got %+v\nwant %+v", round, opts, got, want)
				}
			}
		}
	}
}

func TestSplitIsCompleteAndDisjoint(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for range 200 {
		units := generate(rng, rng.IntN(200))
		opts := balance.Options{Target: time.Duration(1+rng.IntN(600)) * time.Second}
		if rng.IntN(2) == 0 {
			opts = balance.Options{Count: 1 + rng.IntN(20)}
		}
		r := mustSplit(t, units, opts)
		total := 0
		for _, s := range r.Shards {
			if len(s.IDs) == 0 {
				t.Fatalf("empty shard in %+v", r.Shards)
			}
			total += len(s.IDs)
		}
		if total != len(units) {
			t.Fatalf("shards hold %d ids, want %d", total, len(units))
		}
	}
}

func TestSplitGivesOversizedUnitsTheirOwnShard(t *testing.T) {
	units := []balance.Unit{known("big", 500*time.Second), known("edge", 120*time.Second), known("a", 60*time.Second), known("b", 50*time.Second)}
	r := mustSplit(t, units, balance.Options{Target: 120 * time.Second})
	if !slices.Equal(r.Oversized, []string{"big"}) {
		t.Fatalf("oversized = %v, want [big]", r.Oversized)
	}
	first := r.Shards[0]
	if !first.Oversized || !slices.Equal(first.IDs, []string{"big"}) {
		t.Fatalf("first shard = %+v, want big alone and oversized", first)
	}
	for _, s := range r.Shards[1:] {
		if s.Oversized {
			t.Fatalf("shard %+v marked oversized; a unit equal to the target is not oversized", s)
		}
	}
	if got := len(r.Shards); got != 3 {
		t.Fatalf("shards = %d, want 3 (one oversized plus ceil(230s/120s))", got)
	}
}

func TestSplitSpreadsUnknownUnits(t *testing.T) {
	t.Run("all unknown with a count", func(t *testing.T) {
		var units []balance.Unit
		for i := range 10 {
			units = append(units, unknown(fmt.Sprintf("u%d", i)))
		}
		r := mustSplit(t, units, balance.Options{Count: 3})
		sizes := []int{}
		for _, s := range r.Shards {
			sizes = append(sizes, len(s.IDs))
		}
		slices.Sort(sizes)
		if !slices.Equal(sizes, []int{3, 3, 4}) {
			t.Fatalf("shard sizes = %v, want [3 3 4]", sizes)
		}
	})
	t.Run("all unknown with a target", func(t *testing.T) {
		r := mustSplit(t, []balance.Unit{unknown("a"), unknown("b")}, balance.Options{Target: time.Minute})
		if len(r.Shards) != 1 || r.Estimate != 0 {
			t.Fatalf("got %+v, want one shard and a zero estimate", r)
		}
	})
	t.Run("unknown units take the median and never share one shard", func(t *testing.T) {
		units := []balance.Unit{
			known("k1", 100*time.Second), known("k2", 100*time.Second), known("k3", 10*time.Second),
			unknown("x1"), unknown("x2"), unknown("x3"),
		}
		r := mustSplit(t, units, balance.Options{Count: 3})
		if r.Estimate != 100*time.Second {
			t.Fatalf("estimate = %v, want the median 100s", r.Estimate)
		}
		for _, s := range r.Shards {
			n := 0
			for _, id := range s.IDs {
				if strings.HasPrefix(id, "x") {
					n++
				}
			}
			if n > 1 {
				t.Fatalf("shard %v holds %d unknown units, want at most 1", s.IDs, n)
			}
		}
	})
}

func TestSplitEmptyInput(t *testing.T) {
	r := mustSplit(t, nil, balance.Options{Target: time.Second})
	if len(r.Shards) != 0 || r.Quality.Ratio != 1 {
		t.Fatalf("got %+v, want no shards and ratio 1", r)
	}
}

func TestSplitTargetVersusCount(t *testing.T) {
	var units []balance.Unit
	for i := range 12 {
		units = append(units, known(fmt.Sprintf("u%02d", i), 10*time.Second))
	}
	if got := len(mustSplit(t, units, balance.Options{Target: 25 * time.Second}).Shards); got != 5 {
		t.Fatalf("target shards = %d, want ceil(120/25) = 5", got)
	}
	r := mustSplit(t, units, balance.Options{Count: 4})
	if len(r.Shards) != 4 || r.Quality.Ratio != 1 || r.Quality.Max != 30*time.Second {
		t.Fatalf("count result = %+v, want 4 even shards of 30s", r)
	}
	if got := len(mustSplit(t, units[:2], balance.Options{Count: 5}).Shards); got != 2 {
		t.Fatalf("shards = %d, want empty shards dropped", got)
	}
}

func TestSplitRejectsInvalidInput(t *testing.T) {
	cases := map[string]struct {
		units []balance.Unit
		opts  balance.Options
	}{
		"no target or count":    {nil, balance.Options{}},
		"both target and count": {nil, balance.Options{Target: time.Second, Count: 2}},
		"negative count":        {nil, balance.Options{Count: -1}},
		"empty id":              {[]balance.Unit{known("", time.Second)}, balance.Options{Count: 1}},
		"duplicate id":          {[]balance.Unit{known("a", time.Second), unknown("a")}, balance.Options{Count: 1}},
		"negative cost":         {[]balance.Unit{known("a", -time.Second)}, balance.Options{Count: 1}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := balance.Split(c.units, c.opts); !errors.Is(err, balance.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestVerifyNamesEveryProblem(t *testing.T) {
	units := []balance.Unit{unknown("a"), unknown("b"), unknown("c")}
	shards := []balance.Shard{{IDs: []string{"a", "c"}}, {IDs: []string{"c", "z"}}}
	err := balance.Verify(units, shards)
	if !errors.Is(err, balance.ErrIncomplete) {
		t.Fatalf("err = %v, want ErrIncomplete", err)
	}
	want := "incomplete split: missing b; doubled c; unexpected z"
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}

func TestSplitRealisticLongTail(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	units := []balance.Unit{known("giant", 3000*time.Second)}
	for i, s := range []int{300, 420, 550, 700} {
		units = append(units, known(fmt.Sprintf("large%d", i), time.Duration(s)*time.Second))
	}
	for i := range 380 {
		units = append(units, known(fmt.Sprintf("small%03d", i), time.Duration(rng.IntN(10_000))*time.Millisecond))
	}
	for i := range 15 {
		units = append(units, unknown(fmt.Sprintf("new%02d", i)))
	}
	target := 120 * time.Second
	r := mustSplit(t, units, balance.Options{Target: target})
	var largest time.Duration
	oversized := map[string]bool{}
	for _, id := range r.Oversized {
		oversized[id] = true
	}
	for _, u := range units {
		if u.Known && !oversized[u.ID] {
			largest = max(largest, u.Cost)
		}
	}
	largest = max(largest, r.Estimate)
	if len(r.Oversized) != 5 {
		t.Fatalf("oversized = %v, want the giant and the four large units", r.Oversized)
	}
	for _, s := range r.Shards {
		if !s.Oversized && s.Cost > target+largest {
			t.Fatalf("shard cost %v exceeds target %v plus largest unit %v", s.Cost, target, largest)
		}
	}
	if r.Quality.Max != 3000*time.Second || r.Quality.Min <= 0 || r.Quality.Ratio <= 0 {
		t.Fatalf("quality = %+v", r.Quality)
	}
}
