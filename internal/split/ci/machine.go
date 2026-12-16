package ci

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

const (
	machineWork = 4_000_000
	worthMoving = 10 * time.Millisecond
	maxCutTries = 24
	leastStart  = 20 * time.Millisecond
)

type machine struct {
	places   float64
	overhead time.Duration
}

type chain struct {
	pkg string
	sum time.Duration
}

type load struct {
	units  []string
	chains map[string]time.Duration
	sum    time.Duration
	top    [3]chain
	cost   time.Duration
}

func (m machine) known() bool { return m.places > 0 }

func (m machine) cost(units []string, weights map[string]time.Duration) time.Duration {
	if !m.known() {
		return shardCost(units, weights, m.overhead)
	}
	return m.load(units, weights).cost
}

func (m machine) wall(pkgs int, longest, sum time.Duration) time.Duration {
	return m.overhead*time.Duration(pkgs) + max(longest, time.Duration(float64(sum)/m.places))
}

func (m machine) load(units []string, weights map[string]time.Duration) load {
	l := load{units: slices.Clone(units), chains: map[string]time.Duration{}}
	for _, u := range units {
		pkg, _, _ := strings.Cut(u, " ")
		l.chains[pkg] += weights[u]
		l.sum += weights[u]
	}
	m.settle(&l)
	return l
}

func (m machine) settle(l *load) {
	l.top = [3]chain{}
	for pkg, d := range l.chains {
		c := chain{pkg, d}
		for i, t := range l.top {
			if t.pkg == "" || c.sum > t.sum || (c.sum == t.sum && c.pkg < t.pkg) {
				l.top[i], c = c, t
			}
			if c.pkg == "" {
				break
			}
		}
	}
	l.cost = m.wall(len(l.chains), l.top[0].sum, l.sum)
}

func (m machine) after(l load, out, in string, weights map[string]time.Duration) time.Duration {
	pkgs, sum := len(l.chains), l.sum
	from, to := "", ""
	var left, grown time.Duration
	if out != "" {
		from, _, _ = strings.Cut(out, " ")
		left = l.chains[from] - weights[out]
		sum -= weights[out]
		if out == from || !hasOther(l.units, from, out) {
			pkgs--
		}
	}
	if in != "" {
		to, _, _ = strings.Cut(in, " ")
		grown = weights[in]
		sum += weights[in]
		switch have, ok := l.chains[to]; {
		case to == from:
			grown += left
			if pkgs < len(l.chains) {
				pkgs++
			}
		case ok:
			grown += have
		default:
			pkgs++
		}
	}
	longest := max(left, grown)
	for _, t := range l.top {
		if t.pkg != "" && t.pkg != from && t.pkg != to {
			longest = max(longest, t.sum)
			break
		}
	}
	return m.wall(pkgs, longest, sum)
}

func hasOther(units []string, pkg, unit string) bool {
	return slices.ContainsFunc(units, func(u string) bool {
		p, _, _ := strings.Cut(u, " ")
		return p == pkg && u != unit
	})
}

func (m machine) change(l *load, out, in string, weights map[string]time.Duration) {
	if out != "" {
		l.units = slices.Delete(l.units, slices.Index(l.units, out), slices.Index(l.units, out)+1)
	}
	if in != "" {
		l.units = append(l.units, in)
	}
	*l = m.load(l.units, weights)
}

// pack spreads units over k machines. One more package never counts as free there, even when the learned overhead is 0: the
// packages would pile up beside the longest one while another machine stays idle.
func (m machine) pack(units []string, weights map[string]time.Duration, k int) [][]string {
	told := m
	m.overhead = max(m.overhead, leastStart)
	order := slices.Clone(units)
	slices.SortFunc(order, func(a, b string) int { return cmp.Or(cmp.Compare(weights[b], weights[a]), strings.Compare(a, b)) })
	loads := make([]load, k)
	for i := range loads {
		loads[i] = m.load(nil, weights)
	}
	for _, u := range order {
		to := 0
		var best time.Duration
		for i := range loads {
			c := m.after(loads[i], "", u, weights)
			if i == 0 || c < best || (c == best && loads[i].sum < loads[to].sum) {
				to, best = i, c
			}
		}
		m.change(&loads[to], "", u, weights)
	}
	work := machineWork
	for range 2 {
		for work > 0 && m.relieve(loads, weights, &work) {
		}
		for m.gather(loads, weights) {
		}
	}
	for work > 0 && m.save(loads, weights, &work) {
	}
	bins := make([]bin, k)
	for i, l := range loads {
		bins[i] = bin{ids: l.units, sum: told.load(l.units, weights).cost}
	}
	return arrange(bins)
}

func slowest(loads []load) int {
	h := 0
	for i := range loads {
		if loads[i].cost > loads[h].cost {
			h = i
		}
	}
	return h
}

func (m machine) relieve(loads []load, weights map[string]time.Duration, work *int) bool {
	h := slowest(loads)
	type step struct {
		out, in string
		to      int
	}
	best, found := loads[h].cost, false
	var pick step
	try := func(s step) {
		*work--
		if c := max(m.after(loads[h], s.out, s.in, weights), m.after(loads[s.to], s.in, s.out, weights)); c < best {
			best, pick, found = c, s, true
		}
	}
	for _, u := range loads[h].units {
		for to := range loads {
			if to != h {
				try(step{out: u, to: to})
			}
		}
	}
	if !found && len(weights) <= swapItems {
		for _, u := range loads[h].units {
			for to := range loads {
				if to == h || *work <= 0 {
					continue
				}
				for _, v := range loads[to].units {
					try(step{out: u, in: v, to: to})
				}
			}
		}
	}
	if !found {
		return false
	}
	m.change(&loads[h], pick.out, pick.in, weights)
	m.change(&loads[pick.to], pick.in, pick.out, weights)
	return true
}

func (m machine) gather(loads []load, weights map[string]time.Duration) bool {
	peak := loads[slowest(loads)].cost
	for from := range loads {
		for _, pkg := range cutPackages(loads[from].units) {
			var holders []int
			for i := range loads {
				if _, ok := loads[i].chains[pkg]; ok && i != from {
					holders = append(holders, i)
				}
			}
			if len(holders) == 0 {
				continue
			}
			next := slices.Clone(loads)
			var stay, moving []string
			for _, u := range loads[from].units {
				if p, _, _ := strings.Cut(u, " "); p == pkg {
					moving = append(moving, u)
				} else {
					stay = append(stay, u)
				}
			}
			next[from] = m.load(stay, weights)
			slices.SortStableFunc(moving, func(a, b string) int { return cmp.Compare(weights[b], weights[a]) })
			for _, u := range moving {
				to := holders[0]
				for _, h := range holders[1:] {
					if m.after(next[h], "", u, weights) < m.after(next[to], "", u, weights) {
						to = h
					}
				}
				next[to] = m.load(append(slices.Clone(next[to].units), u), weights)
			}
			if next[slowest(next)].cost <= peak {
				copy(loads, next)
				return true
			}
		}
	}
	return false
}

func (m machine) save(loads []load, weights map[string]time.Duration, work *int) bool {
	peak := loads[slowest(loads)].cost
	gain, unit, src, dst := worthMoving, "", 0, 0
	for from := range loads {
		for _, u := range loads[from].units {
			less := m.after(loads[from], u, "", weights)
			for to := range loads {
				if to == from {
					continue
				}
				*work--
				more := m.after(loads[to], "", u, weights)
				if g := loads[from].cost - less - (more - loads[to].cost); more <= peak && g > gain {
					gain, unit, src, dst = g, u, from, to
				}
			}
		}
	}
	if unit == "" {
		return false
	}
	m.change(&loads[src], unit, "", weights)
	m.change(&loads[dst], "", unit, weights)
	return true
}
