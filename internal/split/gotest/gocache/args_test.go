package gocache_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/gotest/gocache"
)

func TestParseCallRendersTheTestArgumentsAsGoTestDoes(t *testing.T) {
	cases := map[string]struct {
		words, goflags []string
		args, build    []string
		packages       []string
	}{
		"json only": {
			words: []string{"-json", "./..."}, args: []string{"-test.v=test2json", "-test.timeout=10m0s"}, packages: []string{"./..."},
		},
		"plain": {
			words: []string{"example.com/a"}, args: []string{"-test.timeout=10m0s"}, packages: []string{"example.com/a"},
		},
		"a cut package with its own run pattern and an explicit timeout": {
			words:    []string{"-debug-actiongraph=/r/g.json", "-json", "-run", "^(TestA|TestB)$", "-timeout=90s", "-short", "example.com/a"},
			args:     []string{"-test.v=test2json", "-test.run=^(TestA|TestB)$", "-test.timeout=1m30s", "-test.short=true"},
			packages: []string{"example.com/a"},
		},
		"build flags reach go list, not the test binary": {
			words: []string{"-json", "-race", "-tags", "x,y", "-mod=mod", "-gcflags=-N", "-parallel=0x10", "./a"}, goflags: []string{"-trimpath"},
			args: []string{"-test.v=test2json", "-test.timeout=10m0s", "-test.parallel=16"}, build: []string{"-race=true", "-tags=x,y", "-mod=mod"},
			packages: []string{"./a"},
		},
		"test.-prefixed flags": {
			words: []string{"-test.run=X", "-test.failfast=false", "./a"},
			args:  []string{"-test.timeout=10m0s", "-test.run=X", "-test.failfast=false"}, packages: []string{"./a"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := gocache.ParseCall(c.words, c.goflags)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.TestArgs, c.args) || !slices.Equal(got.Build, c.build) || !slices.Equal(got.Packages, c.packages) {
				t.Fatalf("ParseCall(%q) = %+v; want args %q build %q packages %q", c.words, got, c.args, c.build, c.packages)
			}
		})
	}
}

func TestParseCallRefusesWhatItDoesNotMirror(t *testing.T) {
	cases := map[string]struct{ words, goflags []string }{
		"-count=1":                    {words: []string{"-json", "-count=1", "./..."}},
		"-v":                          {words: []string{"-json", "-v", "./..."}},
		"-cover":                      {words: []string{"-cover", "./..."}},
		"-exec":                       {words: []string{"-exec", "w", "./..."}},
		"-args":                       {words: []string{"./a", "-args", "-x"}},
		"a flag after the packages":   {words: []string{"./a", "-short"}},
		"-count=1 in GOFLAGS":         {words: []string{"./a"}, goflags: []string{"-count=1"}},
		"a test flag in GOFLAGS":      {words: []string{"./a"}, goflags: []string{"-short"}},
		"a missing value":             {words: []string{"-run"}},
		"a value of the wrong type":   {words: []string{"-timeout=soon", "./a"}},
		"an overlay outside the tree": {words: []string{"-overlay=/x.json", "./a"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := gocache.ParseCall(c.words, c.goflags); err == nil {
				t.Fatalf("ParseCall(%q, %q) = %+v, want an error", c.words, c.goflags, got)
			}
		})
	}
}

func TestCacheArgsKeepsWhatGoTestsCacheKeysOn(t *testing.T) {
	got, ok := gocache.CacheArgs([]string{"-test.v=test2json", "-test.coverprofile=c.out", "-test.run=X", "-test.timeout=10m0s"})
	if want := []string{"-test.v=test2json", "-test.run=X", "-test.timeout=10m0s"}; !ok || !slices.Equal(got, want) {
		t.Fatalf("CacheArgs = %q, %v; want %q", got, ok, want)
	}
	for _, uncacheable := range []string{"-test.count=1", "-test.benchmem=true", "-x", "-test.short"} {
		if _, ok := gocache.CacheArgs([]string{"-test.run=X", uncacheable}); ok {
			t.Errorf("CacheArgs accepted %q, which go test does not cache", uncacheable)
		}
	}
}

func TestLinksMapsEachTestRunToItsTestBinaryLink(t *testing.T) {
	graph := `[
		{"ID": 0, "Mode": "go test", "Deps": [1, 4]},
		{"ID": 1, "Mode": "test run", "Package": "example.com/a", "Deps": [2]},
		{"ID": 2, "Mode": "test barrier", "Deps": [3]},
		{"ID": 3, "Mode": "link", "Package": "example.com/a.test", "ActionID": "linkA"},
		{"ID": 4, "Mode": "test run", "Package": "example.com/b", "Deps": [5]},
		{"ID": 5, "Mode": "link", "Package": "example.com/b.test", "ActionID": "linkB"},
		{"ID": 6, "Mode": "test run", "Package": "example.com/notests"},
		{"ID": 7, "Mode": "build", "Package": "example.com/a", "ActionID": "compileA"}
	]`
	got, err := gocache.Links(strings.NewReader(graph))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["example.com/a"] != "linkA" || got["example.com/b"] != "linkB" || got["example.com/notests"] != "" {
		t.Fatalf("Links = %v", got)
	}
	for name, bad := range map[string]string{
		"not json":                    `{`,
		"no test run":                 `[{"Mode": "link", "Package": "x.test", "ActionID": "l"}]`,
		"a link without an action ID": `[{"Mode": "test run", "Package": "x"}, {"Mode": "link", "Package": "x.test"}]`,
	} {
		if _, err := gocache.Links(strings.NewReader(bad)); err == nil {
			t.Errorf("Links accepted %s", name)
		}
	}
}
