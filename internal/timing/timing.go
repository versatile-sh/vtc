// Package timing stores recent durations of test units and estimates them for stable shard plans.
package timing

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Schema is the timing file version this package writes.
const Schema = 2

// DefaultKeep is the number of samples kept per unit when a file or store does not set one.
const DefaultKeep = 5

// DefaultNoise is the spread above which a unit is noisy.
const DefaultNoise = 0.5

// ErrConflict is returned by Merge when files disagree on step or splitter.
var ErrConflict = errors.New("conflicting timing identity")

// File is a versioned set of unit samples and package build costs.
type File struct {
	Schema   int             `json:"schema"`
	Keep     int             `json:"keep"`
	Step     string          `json:"step,omitempty"`
	Splitter string          `json:"splitter,omitempty"`
	Plans    int             `json:"plans,omitempty"`
	Units    map[string]Unit `json:"units"`
	Build    map[string]Cost `json:"build,omitempty"`
	Overhead []Sample        `json:"overhead,omitempty"`
	Startup  []Sample        `json:"startup,omitempty"`
	Machines []Machine       `json:"machines,omitempty"`
}

// Unit is the sample history of one test unit, Seen, the last plan generation that listed it, NoCut, set once a shard found the test
// fails when only some of its subtests run, so no plan cuts it again, and Last, how its newest run ended when no sample tells it.
type Unit struct {
	Samples []Sample `json:"samples"`
	Seen    int      `json:"seen,omitempty"`
	NoCut   bool     `json:"nocut,omitempty"`
	Last    *Outcome `json:"last,omitempty"`
}

// Failed, Flaky and Passed are the results of an Outcome; a flaky unit failed and then passed.
const (
	Failed = "failed"
	Flaky  = "flaky"
	Passed = "passed"
)

// Outcome is how a run of a unit ended, and when.
type Outcome struct {
	At     time.Time `json:"at"`
	Result string    `json:"result"`
}

// Sample is one measured run of a unit: duration in milliseconds, when it ran, whether it passed, how many shards its machine ran
// at once when that was more than one, and the plan generation it ran under, which orders samples before the clock does.
type Sample struct {
	Milliseconds int64     `json:"ms"`
	At           time.Time `json:"at"`
	Pass         bool      `json:"pass"`
	AtOnce       int16     `json:"at_once,omitempty"`
	Gen          int       `json:"gen,omitempty"`
}

// Cost is one package's compile and link time in seconds, apart from test time, measured at At.
type Cost struct {
	Compile float64   `json:"compile_s"`
	Link    float64   `json:"link_s"`
	At      time.Time `json:"at"`
}

// Store is the timing file at Path. A zero Keep or Noise selects DefaultKeep or DefaultNoise.
type Store struct {
	Path  string
	Keep  int
	Noise float64
}

// Run is one execution's unit results and optional per-package build costs; Gen is its plan generation, if any, AtOnce as in Sample,
// and Ended the result of each unit that a passing sample does not tell: Failed, Flaky, or Passed for one with no time.
type Run struct {
	Gen    int
	At     time.Time
	AtOnce int16
	Units  []Result
	Build  map[string]Cost
	Ended  map[string]string
}

// Result is the duration and verdict of one unit in a Run.
type Result struct {
	Unit         string
	Milliseconds int64
	Pass         bool
}

// Estimate returns the nearest-rank 75th percentile of passing samples, or of every sample when none passed.
// Rank is ceil(0.75*n) on durations sorted ascending; ok is false when the unit has no samples.
func (f File) Estimate(unit string) (time.Duration, bool) {
	ms, ok := f.sampleMS(unit)
	if !ok {
		return 0, false
	}
	return time.Duration(nearest(ms, 3, 4)) * time.Millisecond, true
}

// Ended returns how the newest recorded run of the unit ended when it did not simply pass: Failed or Flaky, else "".
func (f File) Ended(unit string) string {
	if last := f.Units[unit].last(); last != nil && last.Result != Passed {
		return last.Result
	}
	return ""
}

func (u Unit) last() *Outcome {
	if u.Last == nil || slices.ContainsFunc(u.Samples, func(s Sample) bool { return s.Pass && s.At.After(u.Last.At) }) {
		return nil
	}
	return u.Last
}

func newest(a, b *Outcome) *Outcome {
	switch {
	case a == nil:
		return b
	case b == nil || a.At.After(b.At):
		return a
	case b.At.After(a.At) || a.Result == Passed || b.Result == Failed:
		return b
	}
	return a
}

// Spread returns (max-min)/p50 for the same samples Estimate uses; p50 is the nearest rank ceil(0.5*n).
// ok is false when the unit has no samples. The ratio is +Inf when p50 is 0 and the samples differ.
func (f File) Spread(unit string) (float64, bool) {
	ms, ok := f.sampleMS(unit)
	if !ok {
		return 0, false
	}
	low := float64(ms[0])
	high := float64(ms[len(ms)-1])
	mid := float64(nearest(ms, 1, 2))
	if mid == 0 {
		if high == low {
			return 0, true
		}
		return math.Inf(1), true
	}
	return (high - low) / mid, true
}

// Noisy reports whether the unit's spread is above DefaultNoise. An unknown unit is not noisy.
func (f File) Noisy(unit string) bool {
	return f.NoisyAbove(unit, DefaultNoise)
}

// NoisyAbove reports whether the unit's spread is above threshold. An unknown unit is not noisy.
func (f File) NoisyAbove(unit string, threshold float64) bool {
	ratio, ok := f.Spread(unit)
	return ok && ratio > threshold
}

// Record appends the run and keeps the Keep most recent samples of each unit, ordered by run time.
// A zero Keep means DefaultKeep. A later build time wins; on a tie the higher compile, then link, wins.
func (f *File) Record(run Run) error {
	if err := validateRun(run); err != nil {
		return err
	}
	if f.Schema == 0 {
		f.Schema = Schema
	}
	if f.Schema != Schema {
		return fmt.Errorf("timing schema %d", f.Schema)
	}
	if f.Keep <= 0 {
		f.Keep = DefaultKeep
	}
	if f.Units == nil {
		f.Units = map[string]Unit{}
	}
	at := run.At.UTC()
	for _, result := range run.Units {
		unit := f.Units[result.Unit]
		unit.Samples = append(unit.Samples, Sample{
			Milliseconds: result.Milliseconds,
			At:           at,
			Pass:         result.Pass,
			AtOnce:       run.AtOnce,
			Gen:          run.Gen,
		})
		unit.Samples = trimSamples(unit.Samples, f.Keep)
		f.Units[result.Unit] = unit
	}
	for name, result := range run.Ended {
		unit := f.Units[name]
		unit.Last = newest(unit.Last, &Outcome{At: at, Result: result})
		f.Units[name] = unit
	}
	if len(run.Build) > 0 && f.Build == nil {
		f.Build = map[string]Cost{}
	}
	for pkg, cost := range run.Build {
		next := Cost{Compile: cost.Compile, Link: cost.Link, At: at}
		if prev, ok := f.Build[pkg]; ok {
			next = betterCost(prev, next)
		}
		f.Build[pkg] = next
	}
	return nil
}

// Estimate returns the estimate stored at Path. The bool is false when the unit is unknown.
func (s Store) Estimate(unit string) (time.Duration, bool, error) {
	f, err := s.Load()
	if err != nil {
		return 0, false, err
	}
	d, ok := f.Estimate(unit)
	return d, ok, nil
}

// Spread returns the spread stored at Path. The bool is false when the unit is unknown.
func (s Store) Spread(unit string) (float64, bool, error) {
	f, err := s.Load()
	if err != nil {
		return 0, false, err
	}
	ratio, ok := f.Spread(unit)
	return ratio, ok, nil
}

// Noisy reports whether the unit stored at Path is above the store threshold.
// A zero Noise means DefaultNoise. An unknown unit is not noisy.
func (s Store) Noisy(unit string) (bool, error) {
	f, err := s.Load()
	if err != nil {
		return false, err
	}
	return f.NoisyAbove(unit, s.noise()), nil
}

func (s Store) noise() float64 {
	if s.Noise > 0 {
		return s.Noise
	}
	return DefaultNoise
}

func (f File) sampleMS(unit string) ([]int64, bool) {
	u, ok := f.Units[unit]
	if !ok || len(u.Samples) == 0 {
		return nil, false
	}
	ms := make([]int64, 0, len(u.Samples))
	for _, sample := range u.Samples {
		if sample.Pass {
			ms = append(ms, sample.Milliseconds)
		}
	}
	if len(ms) == 0 {
		for _, sample := range u.Samples {
			ms = append(ms, sample.Milliseconds)
		}
	}
	slices.Sort(ms)
	return ms, true
}

func nearest(sorted []int64, num, den int) int64 {
	n := len(sorted)
	rank := (n*num + den - 1) / den
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return sorted[rank-1]
}

func trimSamples(samples []Sample, keep int) []Sample {
	slices.SortFunc(samples, compareSamples)
	if len(samples) <= keep {
		return samples
	}
	return append([]Sample(nil), samples[len(samples)-keep:]...)
}

func compareSamples(a, b Sample) int {
	if a.Gen != b.Gen {
		if a.Gen < b.Gen {
			return -1
		}
		return 1
	}
	if c := a.At.Compare(b.At); c != 0 {
		return c
	}
	if a.Milliseconds != b.Milliseconds {
		if a.Milliseconds < b.Milliseconds {
			return -1
		}
		return 1
	}
	if a.Pass == b.Pass {
		return cmp.Compare(a.AtOnce, b.AtOnce)
	}
	if !a.Pass {
		return -1
	}
	return 1
}

func betterCost(a, b Cost) Cost {
	if a.At.Before(b.At) {
		return b
	}
	if b.At.Before(a.At) {
		return a
	}
	if a.Compile != b.Compile {
		if a.Compile > b.Compile {
			return a
		}
		return b
	}
	if a.Link > b.Link {
		return a
	}
	return b
}

func validateRun(run Run) error {
	for _, result := range run.Units {
		if result.Unit == "" {
			return errors.New("timing: empty unit")
		}
	}
	if _, ok := run.Ended[""]; ok {
		return errors.New("timing: empty unit")
	}
	for pkg, cost := range run.Build {
		if pkg == "" {
			return errors.New("timing: empty package")
		}
		if !finite(cost.Compile) || !finite(cost.Link) {
			return errors.New("timing: build cost must be finite")
		}
	}
	return nil
}

func finite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
