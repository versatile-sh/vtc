package gitrepo

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestEntriesOfATreeAreOrderedAsGitOrdersThem(t *testing.T) {
	key := func(n *node) string {
		if n.child != nil {
			return n.name + "/"
		}
		return n.name
	}
	sign := func(n int) int { return max(-1, min(1, n)) }
	r := rand.New(rand.NewPCG(1, 2))
	random := func() *node {
		name := make([]byte, 1+r.IntN(4))
		for i := range name {
			name[i] = "a.-/0\xc3"[r.IntN(6)]
			if name[i] == '/' {
				name[i] = 'b'
			}
		}
		n := &node{name: string(name)}
		if r.IntN(2) == 0 {
			n.child = map[string]*node{}
		}
		return n
	}
	for range 200_000 {
		a, b := random(), random()
		if got, want := sign(a.compare(b)), strings.Compare(key(a), key(b)); got != want {
			t.Fatalf("%q (folder %v) against %q (folder %v): %d, want %d", a.name, a.child != nil, b.name, b.child != nil, got, want)
		}
	}
}
