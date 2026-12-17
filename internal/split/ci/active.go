package ci

import (
	"strings"
	"time"
)

// Subtest is the result of one first-level subtest and its time twice: Elapsed as go test prints it and Active, the sum of
// the intervals in which it ran, leaving out the time a parallel subtest spent paused between its pause and cont events.
type Subtest struct {
	Name      string `json:"name"`
	Result    string `json:"result"`
	ElapsedMS int64  `json:"elapsed_ms"`
	ActiveMS  int64  `json:"active_ms"`
}

type subClock struct {
	top     string
	started time.Time
	running bool
	active  time.Duration
	seen    bool
}

type topClock struct {
	ranAt    time.Time
	first    time.Time
	last     time.Time
	parallel bool
	sub      []string
	paused   bool
	began    time.Time
	resumed  time.Time
	ended    time.Time
}

type clocks struct {
	subs  map[string]*subClock
	tops  map[string]*topClock
	nodes map[string]*nodeClock
	tree  map[string]*tree
}

func newClocks() *clocks {
	return &clocks{subs: map[string]*subClock{}, tops: map[string]*topClock{}, nodes: map[string]*nodeClock{}}
}

func (c *clocks) top(key string) *topClock {
	t := c.tops[key]
	if t == nil {
		t = &topClock{}
		c.tops[key] = t
	}
	return t
}

func (c *clocks) saw(key string) bool {
	if c == nil {
		return false
	}
	for k := range c.nodes {
		if k == key || strings.HasPrefix(k, key+"/") {
			return true
		}
	}
	return false
}

func (c *clocks) observe(e event) {
	if e.Package == "" || e.Test == "" || e.Time.IsZero() {
		return
	}
	n := strings.Count(e.Test, "/")
	if n == 0 {
		c.observeTop(c.top(e.Package+" "+e.Test), e)
	}
	if n == 0 && (e.Action == "run" || e.Action == "cont") {
		c.top(e.Package + " " + e.Test).ranAt = e.Time
		return
	}
	if n < 1 {
		return
	}
	topName, _, _ := strings.Cut(e.Test, "/")
	topKey := e.Package + " " + topName
	key := e.Package + " " + e.Test
	if n <= maxDepth {
		c.node(key).observe(e)
	}
	if n > 1 {
		c.observeDeep(topKey, e)
		return
	}
	s := c.subs[key]
	if s == nil {
		s = &subClock{top: topKey}
		c.subs[key] = s
	}
	t := c.top(topKey)
	switch e.Action {
	case "run":
		s.started, s.running, s.seen = e.Time, true, true
		if t.first.IsZero() || e.Time.Before(t.first) {
			t.first = e.Time
		}
		t.sub = append(t.sub, key)
	case "pause":
		if s.running {
			s.active += e.Time.Sub(s.started)
			s.running = false
		}
		t.parallel = true
	case "cont":
		s.started, s.running = e.Time, true
	case "pass", "fail", "skip":
		if s.running {
			s.active += e.Time.Sub(s.started)
			s.running = false
		}
		if e.Time.After(t.last) {
			t.last = e.Time
		}
	}
}

func (c *clocks) active(key string, elapsed time.Duration) time.Duration {
	if s := c.subs[key]; s != nil && s.seen && s.active > 0 {
		return s.active
	}
	return elapsed
}

func (c *clocks) share(top string, sum time.Duration) float64 {
	t := c.tops[top]
	if t == nil || !t.parallel || sum <= 0 || t.first.IsZero() || t.last.IsZero() {
		return 1
	}
	if span := t.last.Sub(t.first); span > 0 && span < sum {
		return float64(span) / float64(sum)
	}
	return 1
}

func (c *clocks) wall(top string) time.Duration {
	if t := c.tops[top]; t != nil && t.parallel && !t.ranAt.IsZero() && !t.last.IsZero() {
		return t.last.Sub(t.ranAt)
	}
	return 0
}

func (c *clocks) setup(top string, elapsed, sum time.Duration) time.Duration {
	if t := c.tops[top]; t != nil && t.parallel && !t.ranAt.IsZero() && !t.first.IsZero() {
		return max(t.first.Sub(t.ranAt), 0)
	}
	return max(elapsed-sum, 0)
}

func (c *clocks) observeTop(t *topClock, e event) {
	switch e.Action {
	case "run":
		if t.began.IsZero() || e.Time.Before(t.began) {
			t.began = e.Time
		}
	case "pause":
		t.paused = true
	case "cont":
		if t.resumed.IsZero() || e.Time.Before(t.resumed) {
			t.resumed = e.Time
		}
	case "pass", "fail", "skip":
		if e.Time.After(t.ended) {
			t.ended = e.Time
		}
	}
}

func (t *topClock) start() time.Time {
	if !t.resumed.IsZero() {
		return t.resumed
	}
	return t.began
}

func (c *clocks) topShares(times map[string]time.Duration) map[string]time.Duration {
	groups := map[string][]string{}
	for key, t := range c.tops {
		if _, timed := times[key]; timed && t.paused && !t.ended.IsZero() && !t.start().IsZero() {
			pkg, _, _ := strings.Cut(key, " ")
			groups[pkg] = append(groups[pkg], key)
		}
	}
	out := map[string]time.Duration{}
	for _, keys := range groups {
		if len(keys) < 2 {
			continue
		}
		first, last := c.tops[keys[0]].start(), c.tops[keys[0]].ended
		var sum time.Duration
		for _, k := range keys {
			t := c.tops[k]
			if t.start().Before(first) {
				first = t.start()
			}
			if t.ended.After(last) {
				last = t.ended
			}
			sum += times[k]
		}
		span := last.Sub(first)
		if span <= 0 || sum <= span {
			continue
		}
		for _, k := range keys {
			out[k] = time.Duration(float64(times[k]) * float64(span) / float64(sum))
		}
	}
	return out
}
