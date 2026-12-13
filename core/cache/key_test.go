package cache_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/core/cache"
)

func base() cache.Ingredients {
	return cache.Ingredients{
		Definition: "def1", Command: []string{"go test ./..."}, Dir: "sub", Env: map[string]string{"A": "1"},
		Inherited: []string{"HOME=/h", "PATH=/bin"}, Isolate: "", Inputs: []cache.File{{Path: "a.go", Digest: "d1"}, {Path: "b.go", Digest: "d2"}},
		Always: []cache.File{{Path: "mise.toml", Digest: "m1"}}, Modules: []string{"x@v1"}, Tools: []cache.Tool{{Command: "go version", Digest: "g1"}},
		Needs: []cache.Need{{ID: "build", Key: "k1"}}, Units: []string{"m/a"},
	}
}

func TestKeyIsStableAndIgnoresTheOrderOfLists(t *testing.T) {
	a, b := base(), base()
	slices.Reverse(b.Inputs)
	slices.Reverse(b.Inherited)
	b.Units = []string{"m/a"}
	if cache.Key(a) != cache.Key(b) || len(cache.Key(a)) != 64 {
		t.Fatalf("keys %s %s", cache.Key(a), cache.Key(b))
	}
}

func TestEveryIngredientChangesTheKey(t *testing.T) {
	want := cache.Key(base())
	for name, change := range map[string]func(*cache.Ingredients){
		"definition": func(i *cache.Ingredients) { i.Definition = "def2" },
		"command":    func(i *cache.Ingredients) { i.Command = []string{"go test -race ./..."} },
		"dir":        func(i *cache.Ingredients) { i.Dir = "other" },
		"env":        func(i *cache.Ingredients) { i.Env = map[string]string{"A": "2"} },
		"inherited":  func(i *cache.Ingredients) { i.Inherited = []string{"HOME=/h", "PATH=/usr/bin"} },
		"isolate":    func(i *cache.Ingredients) { i.Isolate = "worktree" },
		"input": func(i *cache.Ingredients) {
			i.Inputs = []cache.File{{Path: "a.go", Digest: "d9"}, {Path: "b.go", Digest: "d2"}}
		},
		"new input": func(i *cache.Ingredients) { i.Inputs = append(i.Inputs, cache.File{Path: "c.go", Digest: "d3"}) },
		"always":    func(i *cache.Ingredients) { i.Always = []cache.File{{Path: "mise.toml", Digest: "m2"}} },
		"module":    func(i *cache.Ingredients) { i.Modules = []string{"x@v2"} },
		"tool":      func(i *cache.Ingredients) { i.Tools = []cache.Tool{{Command: "go version", Digest: "g2"}} },
		"need":      func(i *cache.Ingredients) { i.Needs = []cache.Need{{ID: "build", Key: "k2"}} },
		"units":     func(i *cache.Ingredients) { i.Units = []string{"m/b"} },
	} {
		in := base()
		change(&in)
		if cache.Key(in) == want {
			t.Errorf("%s: the key did not change", name)
		}
	}
}

func TestDescribeNamesVariablesButNeverTheirValues(t *testing.T) {
	in := base()
	in.Env = map[string]string{"TOKEN": "s3cr3t"}
	in.Inherited = []string{"API_KEY=hunter2"}
	text := strings.Join(cache.Describe(in), "\n")
	if strings.Contains(text, "s3cr3t") || strings.Contains(text, "hunter2") || !strings.Contains(text, "TOKEN") || !strings.Contains(text, "inherited env: 1 variables") {
		t.Fatalf("describe:\n%s", text)
	}
}
