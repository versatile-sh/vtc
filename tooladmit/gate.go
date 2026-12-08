// Package tooladmit runs the compile, link and vet actions of one go test within a memory budget, so a -p sized for
// test runs does not also put that many compilers and linkers in memory at once.
package tooladmit

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	// SocketEnv names the socket a wrapped go tool asks for admission on.
	SocketEnv = "SHINSOKU_TOOL_ADMIT"
	// FlagEnv holds the -toolexec flag a step command expands where it writes $SHINSOKU_TOOLEXEC; unset, it expands to nothing.
	FlagEnv = "SHINSOKU_TOOLEXEC"
)

var gated = map[string]bool{"compile": true, "link": true, "vet": true}

// Gate admits tool actions in arrival order while their weights fit its slots; a compile weighs 1 and any other tool its
// median measured peak over the compile median, so the slots hold as much memory as that many compiles.
type Gate struct {
	mu      sync.Mutex
	slots   float64
	used    float64
	running int
	queue   []*ticket
	peaks   map[string][]int64
	stats   Stats
}

// Stats is what a gate admitted: actions, how many waited, the most weight held at once and each tool's median peak.
type Stats struct {
	Actions  int
	Waited   int
	MostHeld float64
	Median   map[string]int64
}

type ticket struct {
	weight float64
	ready  chan struct{}
}

// NewGate returns a gate of slots compile-sized actions; fewer than 1 is 1.
func NewGate(slots int) *Gate {
	return &Gate{slots: float64(max(1, slots)), peaks: map[string][]int64{}}
}

// Acquire waits until tool may run and returns the release to call when it ends, with the peak memory it reached in
// KiB (0 when unmeasured); a closed stop gives up the wait and returns false.
func (g *Gate) Acquire(stop <-chan struct{}, tool string) (func(peakKiB int64), bool) {
	g.mu.Lock()
	t := &ticket{weight: g.weight(tool), ready: make(chan struct{})}
	g.queue = append(g.queue, t)
	g.stats.Actions++
	g.admit()
	select {
	case <-t.ready:
	default:
		g.stats.Waited++
	}
	g.mu.Unlock()
	select {
	case <-t.ready:
	case <-stop:
		g.mu.Lock()
		defer g.mu.Unlock()
		select {
		case <-t.ready:
			g.done(t.weight)
		default:
			g.queue = slices.DeleteFunc(g.queue, func(q *ticket) bool { return q == t })
			g.admit()
		}
		return nil, false
	}
	var once sync.Once
	return func(peakKiB int64) {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if peakKiB > 0 {
				g.peaks[tool] = append(g.peaks[tool], peakKiB)
			}
			g.done(t.weight)
		})
	}, true
}

// Stats returns what the gate admitted so far.
func (g *Gate) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.stats
	s.Median = map[string]int64{}
	for tool, p := range g.peaks {
		s.Median[tool] = median(p)
	}
	return s
}

func (g *Gate) done(weight float64) {
	g.used -= weight
	g.running--
	g.admit()
}

func (g *Gate) admit() {
	for len(g.queue) > 0 {
		t := g.queue[0]
		if g.running > 0 && g.used+t.weight > g.slots+1e-9 {
			return
		}
		g.queue = g.queue[1:]
		g.used += t.weight
		g.running++
		g.stats.MostHeld = max(g.stats.MostHeld, g.used)
		close(t.ready)
	}
}

func (g *Gate) weight(tool string) float64 {
	unit, own := median(g.peaks["compile"]), median(g.peaks[tool])
	if unit <= 0 || own <= 0 {
		return 1
	}
	return min(g.slots, float64(own)/float64(unit))
}

func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	return s[len(s)/2]
}

// Gated reports whether a go tool invocation waits for admission: a compile, link or vet action, not a version query.
func Gated(args []string) bool {
	if len(args) == 0 || !gated[toolName(args[0])] {
		return false
	}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-V") || a == "-flags" {
			return false
		}
	}
	return true
}

// IsTool reports whether path is a tool of a Go toolchain, as go passes it to -toolexec: <GOROOT>/pkg/tool/<os_arch>/<name>.
func IsTool(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	return filepath.Base(filepath.Dir(filepath.Dir(path))) == "tool"
}

// String is the one line a step log gets: actions, waits, the most memory held in compiles, each tool's median peak.
func (s Stats) String() string {
	tools := slices.Sorted(maps.Keys(s.Median))
	medians := make([]string, 0, len(tools))
	for _, t := range tools {
		medians = append(medians, fmt.Sprintf("%s %d MiB", t, s.Median[t]/1024))
	}
	line := fmt.Sprintf("shinsoku: tool admission: %d actions, %d waited, at most %.1f compiles of memory at once", s.Actions, s.Waited, s.MostHeld)
	if len(medians) > 0 {
		line += "; median peak " + strings.Join(medians, ", ")
	}
	return line
}

func toolName(path string) string {
	name := path[strings.LastIndexAny(path, `/\`)+1:]
	return strings.TrimSuffix(name, ".exe")
}
