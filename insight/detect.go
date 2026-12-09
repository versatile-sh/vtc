package insight

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Detector kinds: code-level findings read from the profiles of a rerun.
const (
	KindRegexpCompile = "regexp-compile"
	KindEncodeFormat  = "encode-format-heavy"
	KindGCHeavy       = "gc-heavy"
	KindSpin          = "goroutine-spin"
	KindSleepBound    = "sleep-bound"
	KindIgnoresShort  = "ignores-short"
)

const (
	regexpShare  = 0.05
	encodeShare  = 0.15
	gcShare      = 0.25
	spinShare    = 0.2
	sleepCPU     = 0.2
	sleepFloorMS = 2_000
	shortFloorMS = 5_000
)

var (
	regexpFuncs = []string{"regexp.Compile", "regexp.MustCompile", "regexp.compile", "regexp/syntax.Parse"}
	encodeFuncs = []string{"encoding/json.", "fmt.Sprintf", "fmt.Sprint", "fmt.Fprintf", "fmt.(*pp)", "fmt.Errorf"}
	gcFuncs     = []string{"runtime.gcBgMarkWorker", "runtime.gcDrain", "runtime.mallocgc", "runtime.gcAssistAlloc", "runtime.scanobject"}
	spinFuncs   = []string{"runtime.findRunnable", "runtime.schedule", "runtime.procyield", "runtime.osyield", "runtime.futex", "runtime.usleep", "runtime.lock2", "sync.(*Mutex).lockSlow", "runtime.runqgrab"}
)

// Source is what a static read of a package's test files found: its tests and its time.Sleep calls.
type Source struct {
	Tests  []SourceTest
	Sleeps []Site
}

// SourceTest is one top-level test function, where it is and whether it checks testing.Short.
type SourceTest struct {
	Name  string
	Site  Site
	Short bool
}

// Site is a place in the code, written file:line.
type Site struct {
	File string
	Line int64
}

// String writes the site as file:line, or nothing when the file is unknown.
func (s Site) String() string {
	if s.File == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d", s.File, s.Line)
}

// PackageProfile names the files a profile-mode rerun of one Go package wrote, relative to the report folder.
type PackageProfile struct {
	Package string `json:"package"`
	WallMS  int64  `json:"wall_ms"`
	CPUMS   int64  `json:"cpu_ms"`
	CPU     string `json:"cpu,omitempty"`
	Mem     string `json:"mem,omitempty"`
	Top     string `json:"top,omitempty"`
	Error   string `json:"error,omitempty"`
}

// AddProfiles records the reruns of r and their code-level findings, keeping findings ordered by the time at stake.
func (r *Report) AddProfiles(profiles []PackageProfile, found []Finding) {
	r.Profiles = append(r.Profiles, profiles...)
	r.Findings = append(r.Findings, found...)
	sortFindings(r.Findings)
}

// Collected is what a profile-mode rerun of one Go package left: its wall time, its profiles and its sources.
type Collected struct {
	Package string
	WallMS  int64
	CPU     Profile
	Mem     Profile
	Source  Source
	Tests   map[string]int64
	GOROOT  string
}

// Detect names the code-level bottlenecks of one rerun package, each with a site, its share of the time and the fix class.
func Detect(c Collected) []Finding {
	out := []Finding{}
	cpuTotal, cpuAt, hasCPU := c.CPU.Total("cpu")
	if hasCPU && cpuTotal > 0 {
		cpuMS := cpuTotal / 1e6
		add := func(kind string, names []string, floor float64, what string) {
			part, site := c.share(c.CPU, cpuAt, names)
			s := float64(part) / float64(cpuTotal)
			if s < floor {
				return
			}
			subject := cmp.Or(site.String(), c.Package)
			out = append(out, newFinding(kind, subject, int64(s*float64(c.WallMS)),
				fmt.Sprintf("%s takes %.0f%% of the CPU of %s, called from %s", what, s*100, c.Package, cmp.Or(site.String(), "the runtime")),
				map[string]int64{"cpu_ms": cpuMS, "share_pct": int64(s * 100), "wall_ms": c.WallMS}))
		}
		add(KindRegexpCompile, regexpFuncs, regexpShare, "regexp compilation")
		add(KindEncodeFormat, encodeFuncs, encodeShare, "encoding and formatting")
		gcBefore := len(out)
		add(KindGCHeavy, gcFuncs, gcShare, "garbage collection and allocation")
		if len(out) > gcBefore {
			if site := c.topAlloc(); site.File != "" {
				out[len(out)-1].Subject = site.String()
				out[len(out)-1].Detail += "; most bytes are allocated at " + site.String()
			}
		}
		add(KindSpin, spinFuncs, spinShare, "scheduling, spinning and lock contention")
		if c.WallMS >= sleepFloorMS && float64(cpuMS) < sleepCPU*float64(c.WallMS) {
			subject := c.Package
			detail := fmt.Sprintf("%s used %dms of CPU in %dms of wall", c.Package, cpuMS, c.WallMS)
			if len(c.Source.Sleeps) > 0 {
				subject = c.Source.Sleeps[0].String()
				detail += fmt.Sprintf("; its tests call time.Sleep %d times, first at %s", len(c.Source.Sleeps), subject)
			}
			out = append(out, newFinding(KindSleepBound, subject, c.WallMS-cpuMS, detail, map[string]int64{"cpu_ms": cpuMS, "wall_ms": c.WallMS, "sleeps": int64(len(c.Source.Sleeps))}))
		}
	}
	for _, t := range c.Source.Tests {
		ms := c.Tests[t.Name]
		if t.Short || ms < shortFloorMS {
			continue
		}
		out = append(out, newFinding(KindIgnoresShort, t.Site.String(), ms,
			fmt.Sprintf("%s.%s takes %dms and never checks testing.Short", c.Package, t.Name, ms), map[string]int64{"ms": ms}))
	}
	return out
}

func (c Collected) share(p Profile, at int, names []string) (int64, Site) {
	var part int64
	sites := map[Site]int64{}
	for _, s := range p.Stacks {
		if at >= len(s.Values) {
			continue
		}
		hit := -1
		for i, f := range s.Frames {
			if matches(f.Func, names) {
				hit = i
			}
		}
		if hit < 0 {
			continue
		}
		part += s.Values[at]
		for _, f := range s.Frames[hit+1:] {
			if c.user(f) {
				sites[Site{File: f.File, Line: f.Line}] += s.Values[at]
				break
			}
		}
	}
	return part, heaviest(sites)
}

func (c Collected) topAlloc() Site {
	_, at, ok := c.Mem.Total("alloc_space")
	if !ok {
		return Site{}
	}
	sites := map[Site]int64{}
	for _, s := range c.Mem.Stacks {
		if at >= len(s.Values) {
			continue
		}
		for _, f := range s.Frames {
			if c.user(f) {
				sites[Site{File: f.File, Line: f.Line}] += s.Values[at]
				break
			}
		}
	}
	return heaviest(sites)
}

func (c Collected) user(f Frame) bool {
	if f.File == "" || strings.HasPrefix(f.Func, "runtime.") || strings.HasPrefix(f.Func, "testing.") {
		return false
	}
	return c.GOROOT == "" || !strings.HasPrefix(f.File, strings.TrimSuffix(c.GOROOT, "/")+"/")
}

func matches(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func heaviest(sites map[Site]int64) Site {
	var best Site
	var most int64 = -1
	for _, s := range slices.SortedFunc(maps.Keys(sites), func(a, b Site) int { return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line)) }) {
		if sites[s] > most {
			best, most = s, sites[s]
		}
	}
	return best
}
