package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/ci"
)

const ignoredEntries = 200_000

func ignoredTests(ctx context.Context, t ciTarget) map[string][]string {
	roots := []string{t.dir}
	if t.modular() {
		roots = nil
		for _, m := range t.routing.Modules {
			roots = append(roots, filepath.Join(t.dir, m))
		}
	}
	var files []ci.TestFiles
	left := ignoredEntries
	for _, root := range roots {
		out, err := t.base.Run(ctx, root, "git", "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
		if err != nil {
			continue
		}
		for rel := range strings.SplitSeq(string(out), "\x00") {
			if folder, ok := strings.CutSuffix(rel, "/"); ok && !hiddenFromGo(folder) {
				files = append(files, testFilesBelow(root, folder, t.patterns, &left)...)
			}
		}
	}
	found := map[string][]string{}
	for _, f := range files {
		declared, err := ci.Scan([]ci.TestFiles{f})
		switch d := declared[f.ImportPath]; {
		case err != nil:
			found[f.ImportPath] = []string{"(cannot be parsed)"}
		case len(d.Tests) > 0 || d.TestMain:
			found[f.ImportPath] = d.Tests
		}
	}
	if len(found) == 0 {
		return nil
	}
	return found
}

func hiddenFromGo(folder string) bool {
	return slices.ContainsFunc(strings.Split(folder, "/"), func(name string) bool {
		return name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
	})
}

func testFilesBelow(root, folder string, patterns []string, left *int) []ci.TestFiles {
	var out []ci.TestFiles
	_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(folder)), func(full string, d fs.DirEntry, err error) error {
		if *left--; *left < 0 {
			return filepath.SkipAll
		}
		if err != nil {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return filepath.SkipAll
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if _, err := os.Lstat(filepath.Join(full, "go.mod")); err == nil || hiddenFromGo(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if dir, name := path.Split(rel); strings.HasSuffix(name, "_test.go") && !hiddenFromGo(name) && matchesAny(patterns, path.Clean(dir)) {
			out = append(out, ci.TestFiles{ImportPath: rel, Dir: filepath.Dir(full), TestGoFiles: []string{name}})
		}
		return nil
	})
	return out
}

func matchesAny(patterns []string, dir string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		if p != "." && !strings.HasPrefix(p, "./") {
			return true
		}
		base, below := strings.CutSuffix(p, "...")
		base = path.Clean(base)
		return base == dir || below && (base == "." || strings.HasPrefix(dir, base+"/"))
	})
}

func ignoredRefusal(shard int, planned, here map[string][]string) error {
	var only []string
	for _, side := range []struct {
		a, b map[string][]string
		note string
	}{{here, planned, "here"}, {planned, here, "in the plan"}} {
		for _, file := range slices.Sorted(maps.Keys(side.a)) {
			if tests, ok := side.b[file]; !ok || !slices.Equal(tests, side.a[file]) {
				only = append(only, fmt.Sprintf("%s (%s) %s", file, strings.Join(side.a[file], ", "), side.note))
			}
		}
	}
	if len(only) == 0 {
		return nil
	}
	msg := fmt.Sprintf("shard %d refused: the tests in folders git ignores are not the ones the plan saw, so some would run in no shard: %s (fix: generate them in the plan job too, before vtc plan)", shard, strings.Join(only, "; "))
	return coded(codeShardRefused, errors.New(msg))
}
