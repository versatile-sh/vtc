package cover_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

func writeRaw(t *testing.T, dir, name string, rec map[string]any) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlacePutsASourceWhereAChangedFileWouldBe(t *testing.T) {
	root := "/work/app"
	cases := []struct {
		ref, want string
		ok        bool
	}{
		{"/work/app/src/a.ts", "src/a.ts", true},
		{"file:///work/app/src/a.ts", "src/a.ts", true},
		{"http://localhost:3000/@fs/work/app/src/a.ts?t=1", "src/a.ts", true},
		{"http://localhost:3000/src/a.ts?t=1", "src/a.ts", true},
		{"webpack://app/./src/a.ts", "src/a.ts", true},
		{"http://localhost:3000/node_modules/react/index.js", "", false},
		{"/work/app/node_modules/react/index.js", "", false},
		{"http://localhost:3000/", "", false},
	}
	for _, c := range cases {
		got, ok := cover.Place(root, c.ref)
		if got != c.want || ok != c.ok {
			t.Errorf("Place(%q) = %q, %v, want %q, %v", c.ref, got, ok, c.want, c.ok)
		}
	}
}

func TestMatchesErrsTowardAMatch(t *testing.T) {
	for _, c := range []struct {
		id, changed string
		want        bool
	}{
		{"src/a.ts", "src/a.ts", true},
		{"app/src/a.ts", "src/a.ts", true},
		{"src/a.ts", "packages/app/src/a.ts", true},
		{"src/a.ts", "src/b.ts", false},
		{"packages/t/src/", "packages/t/src/x/y.ts", true},
		{"t/src/", "packages/t/src/y.ts", true},
		{"packages/t/src/", "packages/t/dist/y.ts", false},
		{"packages/t/src/", "packages/tt/src/y.ts", false},
		{"xsrc/a.ts", "src/a.ts", false},
	} {
		if got := cover.Matches(c.id, c.changed); got != c.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", c.id, c.changed, got, c.want)
		}
	}
}

func TestLearnKeepsOnlySpecsWithACleanRecord(t *testing.T) {
	root, raw := "/work/app", t.TempDir()
	writeRaw(t, raw, "1.json", map[string]any{"spec": "/work/app/tests/a.spec.ts", "scripts": []any{
		map[string]any{"url": "http://localhost/src/main.ts", "sources": []string{"file:///work/app/src/main.ts", "file:///work/app/src/util.ts"}},
		map[string]any{"url": "http://localhost/node_modules/react/index.js", "sources": []string{"file:///work/app/node_modules/react/index.js"}},
	}})
	writeRaw(t, raw, "2.json", map[string]any{"spec": "/work/app/tests/a.spec.ts", "scripts": []any{
		map[string]any{"url": "http://localhost/src/extra.js", "sources": nil},
	}})
	writeRaw(t, raw, "3.json", map[string]any{"spec": "/work/app/tests/b.spec.ts", "partial": true, "scripts": []any{
		map[string]any{"url": "http://localhost/src/main.ts"},
	}})
	writeRaw(t, raw, "4.json", map[string]any{"spec": "/work/app/tests/c.spec.ts", "scripts": []any{}})
	got, err := cover.Learn(root, []string{raw, filepath.Join(raw, "missing")})
	if err != nil || got.Reason != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := []string{"src/extra.js", "src/main.ts", "src/util.ts"}
	if len(got.Specs) != 1 || !slices.Equal(got.Specs["/work/app/tests/a.spec.ts"], want) {
		t.Fatalf("got %v, want only a.spec.ts with %v", got.Specs, want)
	}
}

func TestLearnRefusesARunThatLeftNoRecordOrUsedAPageOutsideATest(t *testing.T) {
	empty := t.TempDir()
	if got, _ := cover.Learn("/work/app", []string{empty}); !strings.Contains(got.Reason, "no coverage record") || len(got.Specs) != 0 {
		t.Fatalf("empty run: %+v", got)
	}
	raw := t.TempDir()
	writeRaw(t, raw, "1.json", map[string]any{"spec": "", "scripts": []any{}})
	if got, _ := cover.Learn("/work/app", []string{raw}); !strings.Contains(got.Reason, "outside a test") {
		t.Fatalf("page outside a test: %+v", got)
	}
}

func TestMapReachedFollowsTheRecordedSources(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"src/a.ts", "src/b.ts", "src/new.ts"} {
		if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(f)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := cover.Map{Specs: map[string][]string{"t/1.spec.ts": {"src/a.ts"}, "t/2.spec.ts": {"src/b.ts"}}}
	specs := []string{"t/1.spec.ts", "t/2.spec.ts", "t/3.spec.ts"}

	r := m.Reached(root, []string{"src/a.ts"}, specs)
	if r.All || !r.Specs["t/1.spec.ts"] || r.Specs["t/2.spec.ts"] || !r.Specs["t/3.spec.ts"] {
		t.Fatalf("covered file: %+v", r)
	}
	if r := m.Reached(root, []string{"src/new.ts"}, specs); !r.All {
		t.Fatalf("a file nobody exercised must reach everything: %+v", r)
	}
	if r := m.Reached(root, []string{"src/missing.ts"}, specs); !r.All || !strings.Contains(r.Reason, "gone") {
		t.Fatalf("a deleted file must reach everything: %+v", r)
	}
	if r := m.Reached(root, nil, specs); r.All || len(r.Specs) != 1 || !r.Specs["t/3.spec.ts"] {
		t.Fatalf("no change selects only the specs with no record: %+v", r)
	}
}

func TestMapWriteReplacesTheEarlierMapWhole(t *testing.T) {
	path := cover.Path(t.TempDir(), "e2e")
	if err := cover.Write(path, cover.Map{Step: "e2e", Commit: "c1", Specs: map[string][]string{"a": {"x"}, "b": {"y"}}}); err != nil {
		t.Fatal(err)
	}
	if err := cover.Write(path, cover.Map{Step: "e2e", Commit: "c2", Specs: map[string][]string{"a": {"z"}}}); err != nil {
		t.Fatal(err)
	}
	m, ok, err := cover.Read(path)
	if err != nil || !ok || m.Commit != "c2" || len(m.Specs) != 1 || m.Specs["a"][0] != "z" {
		t.Fatalf("got %+v, %v, %v", m, ok, err)
	}
	if _, ok, _ := cover.Read(filepath.Join(t.TempDir(), "none.json")); ok {
		t.Fatal("a missing map must not be read")
	}
}

func TestEnvironKeepsTheNodeOptionsTheUserSet(t *testing.T) {
	got := cover.Environ([]string{"A=1", "NODE_OPTIONS=--max-old-space-size=4096", cover.EnvDir + "=old"}, "/s/collect.cjs", "/raw")
	if !slices.Contains(got, `NODE_OPTIONS=--max-old-space-size=4096 --require="/s/collect.cjs"`) || !slices.Contains(got, cover.EnvDir+"=/raw") || !slices.Contains(got, "A=1") {
		t.Fatalf("got %v", got)
	}
	if n := len(slices.DeleteFunc(slices.Clone(got), func(kv string) bool { return !strings.HasPrefix(kv, cover.EnvDir+"=") })); n != 1 {
		t.Fatalf("the raw directory is set %d times", n)
	}
}

func TestShellPrefixAppendsToTheNodeOptionsOfTheShell(t *testing.T) {
	got := cover.ShellPrefix("/it's/collect.cjs", `"$R.cov"`)
	for _, want := range []string{cover.EnvDir + `="$R.cov"`, `NODE_OPTIONS="${NODE_OPTIONS:+$NODE_OPTIONS }--require=\"/it's/collect.cjs\""`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q does not contain %q", got, want)
		}
	}
}

func TestPreloadWritesTheScriptOnceByContent(t *testing.T) {
	dir := t.TempDir()
	a, err := cover.Preload(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := cover.Preload(dir)
	if err != nil || a != b {
		t.Fatalf("got %q and %q, %v", a, b, err)
	}
	data, err := os.ReadFile(a)
	if err != nil || !strings.Contains(string(data), "SHINSOKU_PW_COVERAGE") {
		t.Fatalf("preload: %v", err)
	}
}

func TestMapExercisedNeverEscalatesForAFileNoSpecLoaded(t *testing.T) {
	m := cover.Map{Specs: map[string][]string{"a": {"src/x.ts"}, "b": {"src/y.ts"}}}
	got := m.Exercised([]string{"src/x.ts", "helpers/h.ts"}, []string{"a", "b"})
	if len(got) != 1 || !got["a"] {
		t.Fatalf("got %v, want only a", got)
	}
}

func TestLearnPlacesASourceNamedRelativeToTheBundlersDirectoryOnTheFileItIs(t *testing.T) {
	root, raw := t.TempDir(), t.TempDir()
	for _, f := range []string{"packages/app/src/plugins/Link/index.tsx", "packages/lib/src/entity.ts", "packages/other/src/plugins/Link/index.tsx", "node_modules/x/src/entity.ts", "packages/t/dist/T.dev.js", "packages/t/src/x.ts", "packages/u/dist/U.js"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeRaw(t, raw, "1.json", map[string]any{"spec": filepath.Join(root, "tests/a.spec.ts"), "scripts": []any{
		map[string]any{"url": "http://localhost/assets/main.js", "sources": []string{"src/plugins/Link/index.tsx", "../lib/src/entity.ts", "src/missing.ts", "../t/dist/T.dev.js", "../u/dist/U.js"}},
	}})
	got, err := cover.Learn(root, []string{raw})
	if err != nil || got.Reason != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := []string{"packages/app/src/plugins/Link/index.tsx", "packages/lib/src/entity.ts", "packages/other/src/plugins/Link/index.tsx", "src/missing.ts", "packages/t/dist/T.dev.js", "packages/t/src/", "packages/u/dist/U.js"}
	slices.Sort(want)
	if ids := got.Specs[filepath.Join(root, "tests/a.spec.ts")]; !slices.Equal(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}
}

func TestLearnPlacesASourceNamedRelativeToTheBundlersDirectoryOnlyOnTheDirectoryItIs(t *testing.T) {
	root, raw := t.TempDir(), t.TempDir()
	for _, f := range []string{"packages/app/src/main.tsx", "packages/app/src/Editor.tsx", "examples/demo/src/Editor.tsx", "examples/demo/src/demo.ts"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeRaw(t, raw, "1.json", map[string]any{"spec": filepath.Join(root, "tests/a.spec.ts"), "scripts": []any{
		map[string]any{"url": "http://localhost/assets/main.js", "sources": []string{"src/main.tsx", "src/Editor.tsx"}},
	}})
	got, err := cover.Learn(root, []string{raw})
	if err != nil || got.Reason != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := []string{"packages/app/src/Editor.tsx", "packages/app/src/main.tsx"}
	if ids := got.Specs[filepath.Join(root, "tests/a.spec.ts")]; !slices.Equal(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}
}

func TestLearnKeepsEveryFileANameFitsWhenTwoDirectoriesCouldBeTheBundlersOwn(t *testing.T) {
	root, raw := t.TempDir(), t.TempDir()
	for _, f := range []string{"packages/app/src/main.tsx", "packages/app/src/Editor.tsx", "examples/demo/src/Editor.tsx", "examples/demo/src/demo.ts"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("export {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeRaw(t, raw, "1.json", map[string]any{"spec": filepath.Join(root, "tests/a.spec.ts"), "scripts": []any{
		map[string]any{"url": "http://localhost/assets/main.js", "sources": []string{"src/main.tsx", "src/demo.ts", "src/Editor.tsx"}},
	}})
	got, err := cover.Learn(root, []string{raw})
	if err != nil || got.Reason != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := []string{"examples/demo/src/Editor.tsx", "examples/demo/src/demo.ts", "packages/app/src/Editor.tsx", "packages/app/src/main.tsx"}
	if ids := got.Specs[filepath.Join(root, "tests/a.spec.ts")]; !slices.Equal(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}
}

func TestEnvironAndShellPrefixCarryTheApplicationOrigins(t *testing.T) {
	env := cover.Environ([]string{cover.EnvOrigins + "=old"}, "/s/collect.cjs", "/raw", "http://a.test", "http://b.test:3000")
	if !slices.Contains(env, cover.EnvOrigins+"=http://a.test,http://b.test:3000") || slices.Contains(env, cover.EnvOrigins+"=old") {
		t.Fatalf("env %v", env)
	}
	if got := cover.ShellPrefix("/s/collect.cjs", `"$R.cov"`, "http://a.test", "bad'origin"); !strings.HasPrefix(got, cover.EnvOrigins+"='http://a.test' ") {
		t.Fatalf("prefix %q", got)
	}
	if got := cover.ShellPrefix("/s/collect.cjs", `"$R.cov"`); strings.Contains(got, cover.EnvOrigins) {
		t.Fatalf("no origins, no variable: %q", got)
	}
}
