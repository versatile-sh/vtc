package ci

import (
	"maps"
	"slices"
	"strings"
	"time"
)

const maxDepth = 8

const unitCap = 30 * time.Second

type nodeClock struct {
	first   time.Time
	end     time.Time
	paused  bool
	elapsed time.Duration
	result  string
}

type tree struct {
	rels  []string
	child map[string][]string
	sums  map[string]time.Duration
}

type scale struct {
	sums   map[string]time.Duration
	nodes  map[string]*nodeClock
	total  time.Duration
	span   time.Duration
	paused bool
	first  time.Time
}

func (c *clocks) node(key string) *nodeClock {
	n := c.nodes[key]
	if n == nil {
		n = &nodeClock{}
		c.nodes[key] = n
	}
	return n
}

func (n *nodeClock) observe(e event) {
	switch e.Action {
	case "run":
		if n.first.IsZero() {
			n.first = e.Time
		}
	case "pause":
		n.paused = true
	case "pass", "fail", "skip":
		n.end, n.result = e.Time, e.Action
		if e.Elapsed != nil {
			n.elapsed = time.Duration(*e.Elapsed * float64(time.Second))
		}
	}
}

func (c *clocks) observeDeep(topKey string, e event) {
	t := c.top(topKey)
	switch e.Action {
	case "run":
		if t.first.IsZero() || e.Time.Before(t.first) {
			t.first = e.Time
		}
	case "pause":
		t.parallel = true
	case "pass", "fail", "skip":
		if e.Time.After(t.last) {
			t.last = e.Time
		}
	}
}

func parentOf(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return ""
}

func (c *clocks) trees() map[string]*tree {
	if c.tree != nil {
		return c.tree
	}
	c.tree = map[string]*tree{}
	seen := map[string]map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(c.nodes)) {
		pkg, name, _ := strings.Cut(key, " ")
		top, rel, _ := strings.Cut(name, "/")
		topKey := pkg + " " + top
		t := c.tree[topKey]
		if t == nil {
			t = &tree{child: map[string][]string{}, sums: map[string]time.Duration{}}
			c.tree[topKey] = t
			seen[topKey] = map[string]bool{}
		}
		t.rels = append(t.rels, rel)
		for p := rel; p != ""; p = parentOf(p) {
			if seen[topKey][p] {
				break
			}
			seen[topKey][p] = true
			t.child[parentOf(p)] = append(t.child[parentOf(p)], p)
		}
	}
	for topKey, t := range c.tree {
		pkg, top, _ := strings.Cut(topKey, " ")
		for _, rel := range t.rels {
			if len(t.child[rel]) > 0 {
				continue
			}
			d := c.nodes[pkg+" "+top+"/"+rel].elapsed
			for p := rel; p != ""; p = parentOf(p) {
				t.sums[p] += d
			}
		}
	}
	return c.tree
}

func (t *tree) chain() (string, []string) {
	prefix := ""
	for range maxDepth - 1 {
		kids := t.child[prefix]
		if len(kids) != 1 || len(t.child[kids[0]]) == 0 {
			return prefix, kids
		}
		prefix = kids[0]
	}
	return prefix, t.child[prefix]
}

func (t *tree) refine(units []string, sc scale) []string {
	var out []string
	var walk func(u string)
	walk = func(u string) {
		if sc.time(u) > unitCap {
			kids := t.child[u]
			for len(kids) == 1 {
				kids = t.child[kids[0]]
			}
			if len(kids) >= 2 {
				for _, k := range kids {
					walk(k)
				}
				return
			}
		}
		out = append(out, u)
	}
	for _, u := range units {
		walk(u)
	}
	return out
}

func unitFor(rel string, isUnit map[string]bool) string {
	for p := rel; p != ""; p = parentOf(p) {
		if isUnit[p] {
			return p
		}
	}
	return ""
}

func (c *clocks) scaleOf(topKey string, units []string) scale {
	t := c.trees()[topKey]
	pkg, top, _ := strings.Cut(topKey, " ")
	isUnit := map[string]bool{}
	sc := scale{sums: t.sums, nodes: map[string]*nodeClock{}}
	for _, u := range units {
		isUnit[u] = true
		sc.total += t.sums[u]
		sc.nodes[u] = c.nodes[pkg+" "+top+"/"+u]
	}
	var end time.Time
	for _, r := range t.rels {
		if unitFor(r, isUnit) == "" {
			continue
		}
		n := c.nodes[pkg+" "+top+"/"+r]
		sc.paused = sc.paused || n.paused
		if !n.first.IsZero() && (sc.first.IsZero() || n.first.Before(sc.first)) {
			sc.first = n.first
		}
		if n.end.After(end) {
			end = n.end
		}
	}
	sc.span = end.Sub(sc.first)
	return sc
}

func (sc scale) time(u string) time.Duration {
	switch n := sc.nodes[u]; {
	case sc.paused && sc.total > 0 && sc.span > 0:
		return time.Duration(float64(sc.span) * float64(sc.sums[u]) / float64(sc.total))
	case n != nil:
		return n.elapsed
	}
	return sc.sums[u]
}

func (c *clocks) unitTimes(topKey string, units []string, topElapsed time.Duration) (map[string]time.Duration, time.Duration) {
	sc := c.scaleOf(topKey, units)
	out := make(map[string]time.Duration, len(units))
	var sum time.Duration
	for _, u := range units {
		out[u] = sc.time(u)
		sum += out[u]
	}
	setup := max(topElapsed-sum, 0)
	if tc := c.tops[topKey]; tc != nil && tc.parallel && !tc.ranAt.IsZero() && !sc.first.IsZero() {
		setup = max(sc.first.Sub(tc.ranAt), 0)
	}
	return out, setup
}

func hasDeep(subs []string) bool {
	return slices.ContainsFunc(subs, func(s string) bool { return strings.Contains(s, "/") })
}

func (s Stream) outsideLeaves(t *tree, frozen []string) []string {
	isUnit := map[string]bool{}
	for _, u := range frozen {
		isUnit[u] = true
	}
	var out []string
	for _, r := range t.rels {
		if len(t.child[r]) == 0 && unitFor(r, isUnit) == "" {
			out = append(out, r)
		}
	}
	return out
}

func (s Stream) learnDescended(p Plan, shard int) ([]string, map[string]bool, map[string]bool) {
	handled, pass := map[string]bool{}, map[string]bool{}
	if s.clock == nil {
		return nil, handled, pass
	}
	shardUnits := map[string]bool{}
	for _, u := range p.Shards[shard].Units {
		shardUnits[u] = true
	}
	var extra []string
	trees := s.clock.trees()
	for _, topKey := range slices.Sorted(maps.Keys(trees)) {
		pkg, test, _ := strings.Cut(topKey, " ")
		t := trees[topKey]
		var units []string
		frozen := p.Subtests[pkg][test]
		rem := topKey + remainderSep
		switch {
		case len(frozen) > 0 && hasDeep(frozen):
			held := p.splitParents(shard)[pkg][test]
			for _, u := range held {
				if u != "" && len(t.under(u)) > 0 {
					units = append(units, u)
				}
			}
			if slices.Contains(held, "") {
				units = append(units, s.outsideLeaves(t, frozen)...)
			}
		case len(frozen) == 0 && s.times[topKey] >= SubtestFloor:
			prefix, kids := t.chain()
			if prefix == "" || len(kids) < minSubtests {
				continue
			}
			units = t.refine(kids, s.clock.scaleOf(topKey, kids))
		default:
			continue
		}
		if len(units) == 0 {
			continue
		}
		times, setup := s.clock.unitTimes(topKey, units, s.times[topKey])
		handled[topKey] = true
		for _, u := range units {
			key := topKey + "/" + u
			s.times[key] = times[u]
			pass[key] = s.unitResult(t, topKey, u) != "fail"
			if !shardUnits[key] {
				extra = append(extra, key)
			}
		}
		if len(frozen) == 0 || shardUnits[rem] {
			s.times[rem] = setup
			if !shardUnits[rem] {
				extra = append(extra, rem)
			}
		}
	}
	return extra, handled, pass
}

func (s Stream) unitResult(t *tree, topKey, u string) string {
	result := "skip"
	for _, r := range t.rels {
		if r != u && !strings.HasPrefix(r, u+"/") {
			continue
		}
		switch n := s.clock.nodes[topKey+"/"+r]; {
		case n.result == "fail":
			return "fail"
		case n.result == "pass":
			result = "pass"
		}
	}
	return result
}

func (s Stream) deepSubtests(p Plan) map[string][]Subtest {
	var out map[string][]Subtest
	if s.clock == nil {
		return out
	}
	trees := s.clock.trees()
	for pkg, tests := range p.Subtests {
		for test, frozen := range tests {
			topKey := pkg + " " + test
			t := trees[topKey]
			if !hasDeep(frozen) || t == nil {
				continue
			}
			var names []string
			for _, u := range frozen {
				if len(t.under(u)) > 0 {
					names = append(names, u)
				}
			}
			names = append(names, s.outsideLeaves(t, frozen)...)
			for _, rel := range names {
				var ms int64
				if n := s.clock.nodes[topKey+"/"+rel]; n != nil {
					ms = n.elapsed.Milliseconds()
				}
				if out == nil {
					out = map[string][]Subtest{}
				}
				out[pkg] = append(out[pkg], Subtest{Name: test + "/" + rel, Result: s.unitResult(t, topKey, rel), ElapsedMS: ms,
					ActiveMS: s.times[topKey+"/"+rel].Milliseconds()})
			}
		}
	}
	return out
}

func (t *tree) under(unit string) []string {
	var out []string
	for _, r := range t.rels {
		if r == unit || strings.HasPrefix(r, unit+"/") {
			out = append(out, r)
		}
	}
	return out
}

func cutSet(subs []string) []string {
	slices.Sort(subs)
	subs = slices.Compact(subs)
	var out []string
	for _, s := range subs {
		if !slices.ContainsFunc(subs, func(o string) bool { return strings.HasPrefix(o, s+"/") }) {
			out = append(out, s)
		}
	}
	return out
}
