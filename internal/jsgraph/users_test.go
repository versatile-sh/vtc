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

func TestALinkReachesTheFileItPointsTo(t *testing.T) {
	root := materialize(t, map[string]string{
		"package.json": "{}\n", "real/x.js": "require('./y')\n", "real/y.js": "1\n", "file.test.js": "require('./x')\n", "dir.test.js": "require('./src/x')\n", "plain.test.js": "1\n",
	}, map[string]string{"x.js": "real/x.js", "src": "real"})
	g, err := Build(root, Config{})
	if err != nil {
		t.Fatal(err)
	}
	tests := []string{"dir.test.js", "file.test.js", "plain.test.js"}
	for changed, want := range map[string][]string{"real/x.js": tests[:2], "real/y.js": tests[:2], "x.js": tests[1:2]} {
		if got, all, why := g.Affected([]string{changed}, tests); all || !slices.Equal(got, want) {
			t.Errorf("%s: %q (all %v, %s), want %q", changed, got, all, why, want)
		}
	}
	if got, want := g.Reached("dir.test.js"), []string{"dir.test.js", "real/x.js", "real/y.js"}; !slices.Equal(got, want) {
		t.Errorf("Reached = %q, want %q", got, want)
	}
}
