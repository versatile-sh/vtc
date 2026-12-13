package cover_test

import (
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

func oldMap() cover.Map {
	return cover.Map{Commit: "c1", Specs: map[string][]string{
		"tests/a.spec.ts": {"src/core.ts", "src/a.ts"},
		"tests/b.spec.ts": {"src/core.ts", "src/b.ts"},
		"tests/c.spec.ts": {"src/c.ts"},
	}, Skips: map[string][]string{"tests/c.spec.ts": {"c skipped"}}}
}

func TestMergeKeepsTheRecordOfASpecThatDidNotRunWhenNothingItExercisedChanged(t *testing.T) {
	fresh := cover.Map{Commit: "c2", Specs: map[string][]string{"tests/a.spec.ts": {"src/core.ts", "src/a.ts"}}}
	got := oldMap().Merge([]string{"src/a.ts"}, map[string]bool{"tests/a.spec.ts": true}, fresh)
	if got.Commit != "c2" || !slices.Equal(got.Specs["tests/c.spec.ts"], []string{"src/c.ts"}) || got.Skips["tests/c.spec.ts"][0] != "c skipped" {
		t.Fatalf("c must keep its record and skips at the new commit: %+v", got)
	}
	if _, ok := got.Specs["tests/b.spec.ts"]; !ok {
		t.Fatalf("b did not run and exercised nothing that changed: %+v", got)
	}
}

func TestMergeDropsTheRecordOfASpecThatDidNotRunWhenAFileItExercisedChanged(t *testing.T) {
	got := oldMap().Merge([]string{"src/core.ts"}, map[string]bool{}, cover.Map{Commit: "c2"})
	if _, ok := got.Specs["tests/a.spec.ts"]; ok {
		t.Fatalf("a exercised core.ts and was not re-recorded: %+v", got)
	}
	if _, ok := got.Specs["tests/c.spec.ts"]; !ok {
		t.Fatalf("c exercised nothing that changed: %+v", got)
	}
}

func TestMergeDropsTheOldRecordOfASpecThatRanInFullWithoutAFreshOne(t *testing.T) {
	got := oldMap().Merge(nil, map[string]bool{"tests/b.spec.ts": true}, cover.Map{Commit: "c2"})
	if _, ok := got.Specs["tests/b.spec.ts"]; ok {
		t.Fatalf("b ran and failed: its old record cannot stand: %+v", got)
	}
}

func TestMergeDropsTheRecordOfASpecWhoseFileChanged(t *testing.T) {
	got := oldMap().Merge([]string{"tests/c.spec.ts"}, map[string]bool{}, cover.Map{Commit: "c2"})
	if _, ok := got.Specs["tests/c.spec.ts"]; ok {
		t.Fatalf("the spec itself changed: %+v", got)
	}
}

func TestMergeMatchesADirectoryIdAgainstAChangedFile(t *testing.T) {
	m := cover.Map{Specs: map[string][]string{"tests/a.spec.ts": {"packages/core/src/"}}}
	got := m.Merge([]string{"packages/core/src/x.ts"}, map[string]bool{}, cover.Map{})
	if len(got.Specs) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestMergeKeepsTheRecordOfAnExercisedFileOnlyWhenTheBuildIsTheSame(t *testing.T) {
	was := oldMap()
	was.Build = &cover.Build{Dir: "dist", Digest: "d1"}
	same := was.Merge([]string{"src/core.ts"}, map[string]bool{}, cover.Map{Commit: "c2", Build: &cover.Build{Dir: "dist", Digest: "d1"}})
	if _, ok := same.Specs["tests/a.spec.ts"]; !ok {
		t.Fatalf("the build did not change, so what a exercised still stands: %+v", same)
	}
	other := was.Merge([]string{"src/core.ts"}, map[string]bool{}, cover.Map{Commit: "c2", Build: &cover.Build{Dir: "dist", Digest: "d2"}})
	if _, ok := other.Specs["tests/a.spec.ts"]; ok {
		t.Fatalf("another build keeps the file-level rule: %+v", other)
	}
	none := oldMap().Merge([]string{"src/core.ts"}, map[string]bool{}, cover.Map{Commit: "c2", Build: &cover.Build{Dir: "dist", Digest: "d1"}})
	if _, ok := none.Specs["tests/a.spec.ts"]; ok {
		t.Fatalf("a map recorded without a build cannot vouch for the same build: %+v", none)
	}
	moved := was.Merge([]string{"tests/a.spec.ts"}, map[string]bool{}, cover.Map{Commit: "c2", Build: &cover.Build{Dir: "dist", Digest: "d1"}})
	if _, ok := moved.Specs["tests/a.spec.ts"]; ok {
		t.Fatalf("a spec that changed loses its record whatever the build: %+v", moved)
	}
}

func TestMergeCarriesTheScriptsASpecLoadedOnlyWhenTheBuildIsTheSame(t *testing.T) {
	build := func(digest string) *cover.Build {
		return &cover.Build{Dir: "dist", Digest: digest, Files: map[string]string{"assets/main.js": digest}}
	}
	was := oldMap()
	was.Build = build("d1")
	was.Loads = map[string][]string{"tests/a.spec.ts": {"assets/main.js"}, "tests/c.spec.ts": {"assets/c.js"}}
	ran := map[string]bool{"tests/a.spec.ts": true}
	same := was.Merge([]string{"src/core.ts"}, ran, cover.Map{Commit: "c2", Build: build("d1"), Specs: map[string][]string{"tests/a.spec.ts": {"src/a.ts"}}, Loads: map[string][]string{"tests/a.spec.ts": {"assets/main.js", "assets/x.js"}}})
	if !slices.Equal(same.Loads["tests/a.spec.ts"], []string{"assets/main.js", "assets/x.js"}) || !slices.Equal(same.Loads["tests/c.spec.ts"], []string{"assets/c.js"}) {
		t.Fatalf("c did not run and keeps its scripts, a has its fresh ones: %+v", same.Loads)
	}
	moved := was.Merge([]string{"src/core.ts"}, ran, cover.Map{Commit: "c2", Build: build("d2"), Specs: map[string][]string{"tests/a.spec.ts": {"src/a.ts"}}, Loads: map[string][]string{"tests/a.spec.ts": {"assets/main.js"}}})
	if _, ok := moved.Loads["tests/c.spec.ts"]; ok {
		t.Fatalf("a spec that did not run must not keep scripts recorded on another build: %+v", moved.Loads)
	}
}
