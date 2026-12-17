package jsgraph

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestReachedNamesFilesOutsideTheRootAndSharedWhatEveryTestLoads(t *testing.T) {
	top := materialize(t, map[string]string{
		"lib/x.js": "require('./y')\n", "lib/y.js": "1\n", "a/package.json": "{}\n", "a/w.test.js": "require('../lib/x')\nrequire('./in')\n", "a/in.js": "1\n",
		"a/setup.js": "require('./part')\n", "a/part.js": "1\n", "a/other.js": "1\n",
	}, nil)
	g, err := Build(filepath.Join(top, "a"), Config{Global: []string{"setup.js"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := g.Reached("w.test.js"), []string{"../lib/x.js", "../lib/y.js", "in.js", "w.test.js"}; !slices.Equal(got, want) {
		t.Errorf("Reached = %q, want %q", got, want)
	}
	if got, want := g.Shared(), []string{"package.json", "part.js", "setup.js"}; !slices.Equal(got, want) {
		t.Errorf("Shared = %q, want %q", got, want)
	}
}
