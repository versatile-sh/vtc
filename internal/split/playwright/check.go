package playwright

import (
	"fmt"
	"maps"
	"slices"

	"github.com/versatile-sh/vtc/internal/balance"
)

// CheckRan fails unless each planned test ran as often as planned names it, once without repeatEach, and nothing unplanned ran.
// A shared id must run once in every shard that ran a non-shared test; ran holds the ids each shard executed.
func CheckRan(planned, shared []string, ran [][]string) error {
	return checkRan(planned, shared, ran, false)
}

// CheckOwnShards is CheckRan for Playwright's own --shard: it runs a project others depend on only in the shards that hold a dependent, so a
// shared id must run in one of them at least and at most once in each.
func CheckOwnShards(planned, shared []string, ran [][]string) error {
	return checkRan(planned, shared, ran, true)
}

func checkRan(planned, shared []string, ran [][]string, own bool) error {
	isShared := make(map[string]bool, len(shared))
	for _, id := range shared {
		isShared[id] = true
	}
	times := make(map[string]int, len(planned))
	for _, id := range planned {
		if id == "" {
			return fmt.Errorf("%w: an empty planned id", ErrInvalidInput)
		}
		times[id]++
	}
	count := map[string]int{}
	active := 0
	for _, ids := range ran {
		busy := false
		for _, id := range ids {
			count[id]++
			busy = busy || !isShared[id]
		}
		if busy {
			active++
		}
	}
	var missing, doubled, unexpected []string
	for _, id := range slices.Sorted(maps.Keys(times)) {
		least, most := 1, 1
		if isShared[id] {
			least, most = active, active
			if own {
				least, most = 1, max(1, active)
			}
		}
		least, most = least*times[id], most*times[id]
		switch n := count[id]; {
		case n < least:
			missing = append(missing, id)
		case n > most:
			doubled = append(doubled, id)
		}
	}
	for id := range count {
		if times[id] == 0 {
			unexpected = append(unexpected, id)
		}
	}
	return balance.Problem(missing, doubled, unexpected)
}

// Check reads the shards' JSON reports and fails unless every listed test ran exactly once across them.
// A test retried and passed is one test, labelled flaky; a test with no result did not run.
func (p Plan) Check(reports [][]byte) error {
	ran := make([][]string, len(reports))
	for i, raw := range reports {
		rep, err := ReadReport(raw)
		if err != nil {
			return err
		}
		for _, r := range rep.Results {
			ran[i] = append(ran[i], r.ID)
		}
	}
	return checkRan(p.IDs(), p.sharedIDs(), ran, p.Mode == ModeShard)
}

// IDs returns the planned test ids in listing order, each as often as a run runs it.
func (p Plan) IDs() []string {
	ids := make([]string, 0, len(p.Tests))
	for _, t := range p.Tests {
		for range max(1, t.Repeat) {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

func (p Plan) sharedIDs() []string {
	var ids []string
	for _, t := range p.Tests {
		if slices.Contains(p.Shared, t.Project) {
			ids = append(ids, t.ID)
		}
	}
	return ids
}
