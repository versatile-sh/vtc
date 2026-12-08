// Package resource estimates what a step costs the machine, from the CPU time and peak memory earlier runs recorded.
package resource

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/schema"
)

// Window is how many of the latest passed runs of a step an estimate reads.
const Window = 5

// Estimate is the cores a step keeps busy (CPU time over wall time) and its peak memory, each the p75 of its window.
type Estimate struct {
	CPUs   float64
	MemKiB int64
}

// Estimates reads runs, oldest first, and returns one estimate per step id that has a passed, measured run.
// Steps reused from an older run, steps that did not pass and steps with no wall time are ignored.
func Estimates(runs []schema.Report) map[string]Estimate {
	cpus := map[string][]float64{}
	mem := map[string][]int64{}
	for _, r := range runs {
		for _, s := range r.Steps {
			if s.Status != schema.StatusPassed || s.ReusedFrom != "" || s.WallMS <= 0 {
				continue
			}
			cpus[s.ID] = append(cpus[s.ID], float64(s.UserCPUMS+s.SystemCPUMS)/float64(s.WallMS))
			mem[s.ID] = append(mem[s.ID], s.PeakRSSKiB)
		}
	}
	out := make(map[string]Estimate, len(cpus))
	for id, c := range cpus {
		out[id] = Estimate{CPUs: p75(last(c)), MemKiB: p75(last(mem[id]))}
	}
	return out
}

func last[T any](v []T) []T {
	return v[max(0, len(v)-Window):]
}

func p75[T float64 | int64](v []T) T {
	s := slices.Clone(v)
	slices.Sort(s)
	return s[int(math.Ceil(0.75*float64(len(s))))-1]
}

// ParseCPUs reads a CPU budget in cores such as 4 or 3.5; 0 is no limit.
func ParseCPUs(text string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("%q: give a number of cores, or 0 for no CPU limit", text)
	}
	return n, nil
}

// ParseMem reads a memory budget such as 512M, 2G or a byte count into KiB; 0 is no limit.
func ParseMem(text string) (int64, error) {
	lower := strings.ToLower(strings.TrimSpace(text))
	digits := strings.TrimRight(lower, "kmgtib")
	factor, ok := map[string]float64{"": 1.0 / 1024, "k": 1, "kb": 1, "kib": 1, "m": 1 << 10, "mb": 1 << 10, "mib": 1 << 10, "g": 1 << 20, "gb": 1 << 20, "gib": 1 << 20, "t": 1 << 30, "tb": 1 << 30, "tib": 1 << 30, "b": 1.0 / 1024}[strings.TrimPrefix(lower, digits)]
	n, err := strconv.ParseFloat(digits, 64)
	if !ok || err != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
		return 0, fmt.Errorf("%q: give a size such as 512M or 2G, or 0 for no memory limit", text)
	}
	if n == 0 {
		return 0, nil
	}
	return max(1, int64(n*factor)), nil
}
