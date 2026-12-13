package playwright

import (
	"time"

	"github.com/versatile-sh/vtc/internal/timing"
)

// Splitter is the name timing files of this package carry.
const Splitter = "playwright"

// TimingRun turns results into one timing run: the final attempt's duration of each test that ran, passing when green.
// A test that did not run or was skipped is left out.
func TimingRun(results []Result, at time.Time) timing.Run {
	run := timing.Run{At: at}
	for _, r := range results {
		if r.Outcome == OutcomeDidNotRun || r.Outcome == OutcomeSkipped {
			continue
		}
		run.Units = append(run.Units, timing.Result{Unit: r.ID, Milliseconds: r.Duration.Milliseconds(), Pass: r.Passed()})
	}
	return run
}

// TimesOf returns the estimate of every unit of a timing file as Times.
func TimesOf(f timing.File) Times {
	out := make(Times, len(f.Units))
	for id := range f.Units {
		if d, ok := f.Estimate(id); ok {
			out[id] = d
		}
	}
	return out
}
