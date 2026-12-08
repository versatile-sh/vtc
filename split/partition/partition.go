// Package partition splits weighted items into a fixed number of bins
// so the heaviest bin is as light as possible.
package partition

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Item is one piece of work with an identifier and a weight.
type Item struct {
	ID     string
	Weight time.Duration
}

// Budget caps the exact search: MaxItems is the most items it accepts, MaxNodes the most search steps it takes;
// zero MaxNodes or MaxTime turns that cap off, and MaxTime reads Now.
type Budget struct {
	MaxItems int
	MaxNodes int
	MaxTime  time.Duration
	Now      func() time.Time
}

// Exact is the shared budget of a planner's exact search: at most 64 items and 500,000 search steps, a few tens of
// milliseconds and the same result on any machine.
var Exact = Budget{MaxItems: 64, MaxNodes: 500_000}

// Bin is one group of item ids, in ascending id order, and their total weight.
type Bin struct {
	IDs    []string
	Weight time.Duration
}

// Result is the k bins, in deterministic order, and the method that built them.
type Result struct {
	Bins   []Bin
	Method string
}

// MethodCKK is the optimal complete Karmarkar-Karp search.
const MethodCKK = "ckk"

// MethodBest is the lightest packing the exact search found before its node budget ran out: lighter than LPT, not proven optimal.
const MethodBest = "ckk-best"

// MethodLPT is the longest-processing-time fallback.
const MethodLPT = "lpt"

// ErrInvalidInput reports a k, an item or a budget the split cannot accept.
var ErrInvalidInput = errors.New("invalid input")

// Split places items into k bins, minimizing the heaviest bin.
// Within budget it runs complete Karmarkar-Karp, keeping its best packing when the node budget runs out; otherwise LPT.
func Split(items []Item, k int, budget Budget) (Result, error) {
	if err := validate(items, k, budget); err != nil {
		return Result{}, err
	}
	if len(items) > budget.MaxItems {
		res, err := longest(items, k)
		if err != nil {
			return Result{}, err
		}
		res.Method = MethodLPT
		return res, nil
	}
	res, done, err := karmarkarKarp(items, k, budget)
	if err != nil {
		return Result{}, err
	}
	if !done {
		res, err = longest(items, k)
		if err != nil {
			return Result{}, err
		}
		res.Method = MethodLPT
		return res, nil
	}
	if res.Method == "" {
		res.Method = MethodCKK
	}
	return res, nil
}

func validate(items []Item, k int, budget Budget) error {
	switch {
	case k <= 0:
		return fmt.Errorf("%w: k must be positive", ErrInvalidInput)
	case budget.MaxItems < 0 || budget.MaxNodes < 0 || budget.MaxTime < 0:
		return fmt.Errorf("%w: budget caps must not be negative", ErrInvalidInput)
	case budget.MaxTime > 0 && budget.Now == nil:
		return fmt.Errorf("%w: time budget needs a clock", ErrInvalidInput)
	}
	seen := make(map[string]bool, len(items))
	var total int64
	for _, it := range items {
		switch {
		case it.ID == "":
			return fmt.Errorf("%w: item with an empty id", ErrInvalidInput)
		case seen[it.ID]:
			return fmt.Errorf("%w: duplicate item %q", ErrInvalidInput, it.ID)
		case it.Weight < 0:
			return fmt.Errorf("%w: item %q has a negative weight", ErrInvalidInput, it.ID)
		case total > math.MaxInt64-int64(it.Weight):
			return fmt.Errorf("%w: weight overflow", ErrInvalidInput)
		}
		seen[it.ID] = true
		total += int64(it.Weight)
	}
	return nil
}

type numbered struct {
	id string
	w  int64
}

func orderItems(items []Item) []numbered {
	out := make([]numbered, len(items))
	for i, it := range items {
		out[i] = numbered{id: it.ID, w: int64(it.Weight)}
	}
	slices.SortFunc(out, func(a, b numbered) int {
		if a.w != b.w {
			if a.w > b.w {
				return -1
			}
			return 1
		}
		return strings.Compare(a.id, b.id)
	})
	return out
}

func longest(items []Item, k int) (Result, error) {
	if k >= len(items) {
		return spread(items, k), nil
	}
	ordered := orderItems(items)
	sums := make([]int64, k)
	ids := make([][]string, k)
	for _, it := range ordered {
		b := 0
		for i := 1; i < k; i++ {
			if sums[i] < sums[b] {
				b = i
			}
		}
		if sums[b] > math.MaxInt64-it.w {
			return Result{}, fmt.Errorf("%w: weight overflow", ErrInvalidInput)
		}
		sums[b] += it.w
		ids[b] = append(ids[b], it.id)
	}
	bins := make([]Bin, k)
	for i := range k {
		bins[i] = Bin{IDs: ids[i], Weight: time.Duration(sums[i])}
	}
	return Result{Bins: arrange(bins)}, nil
}

func spread(items []Item, k int) Result {
	ordered := orderItems(items)
	bins := make([]Bin, k)
	for i, it := range ordered {
		bins[i] = Bin{IDs: []string{it.id}, Weight: time.Duration(it.w)}
	}
	return Result{Bins: arrange(bins)}
}

func heaviest(bins []Bin) int64 {
	var m int64
	for _, b := range bins {
		if int64(b.Weight) > m {
			m = int64(b.Weight)
		}
	}
	return m
}

func arrange(bins []Bin) []Bin {
	for i := range bins {
		slices.Sort(bins[i].IDs)
	}
	slices.SortFunc(bins, func(a, b Bin) int {
		aEmpty, bEmpty := len(a.IDs) == 0, len(b.IDs) == 0
		if aEmpty != bEmpty {
			if aEmpty {
				return 1
			}
			return -1
		}
		if a.Weight != b.Weight {
			if a.Weight > b.Weight {
				return -1
			}
			return 1
		}
		return slices.Compare(a.IDs, b.IDs)
	})
	return bins
}
