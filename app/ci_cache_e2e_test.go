package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

const (
	cacheModule  = "example.com/cch/"
	cacheProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        select: gotest\n        split: {by: gotest, target: 1m}\n"
	cacheNoSel   = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, target: 1m}\n"
)

func cachePackage(name, body string) map[string]string {
	return map[string]string{
		name + "/" + name + ".go":      "package " + name + "\n\n" + body + "\n",
		name + "/" + name + "_test.go": "package " + name + "\n\nimport \"testing\"\n\nfunc TestIt(t *testing.T) { _ = " + strings.ToUpper(name[:1]) + name[1:] + "() }\n",
	}
}

func cacheRepo(t *testing.T, project string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"go.mod": "module example.com/cch\n\ngo 1.21\n", "vtc.yml": project}
	for k, v := range cachePackage("lib", "func Lib() int { return 1 }") {
		files[k] = v
	}
	for k, v := range cachePackage("app", "import \"example.com/cch/lib\"\n\nfunc App() int { return lib.Lib() + 1 }") {
		files[k] = v
	}
	for k, v := range cachePackage("other", "func Other() int { return 3 }") {
		files[k] = v
	}
	writeTree(t, dir, files)
	commitAll(t, dir, ".vtc/\n")
	return dir
}

func cacheEdit(t *testing.T, dir, pkg string) {
	t.Helper()
	f := filepath.Join(dir, pkg, pkg+".go")
	src, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, append(src, []byte("\nvar edited = 1\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "commit", "-q", "-am", "edit "+pkg)
}

func TestCITestServesAnUnchangedPackageFromGosCacheAndReportsIt(t *testing.T) {
	dir := cacheRepo(t, cacheProject)
	env := newEnv(t, dir, "GOCACHE="+t.TempDir())
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	shards := ciShardDirs(2)

	for i := range shards {
		first := mustCLI(t, env, app.ExitOK, "test", "--shard", fmt.Sprint(i), "--out", filepath.Join(".vtc", "first", fmt.Sprint(i)))
		if strings.Contains(first.stdout, "cached") {
			t.Fatalf("the first run of shard %d claims a cached package:\n%s", i, first.stdout)
		}
	}
	for i := range shards {
		out := filepath.Join(".vtc", "second", fmt.Sprint(i))
		again := mustCLI(t, env, app.ExitOK, "test", "--shard", fmt.Sprint(i), "--out", out)
		rec := readShard(t, dir, out)
		if len(rec.Packages) == 0 {
			continue
		}
		want := fmt.Sprintf("%d cached)", len(rec.Packages))
		if !strings.Contains(again.stdout, want) {
			t.Fatalf("a rerun of shard %d on an unchanged tree must serve all %d packages from the test cache and say so (%q):\n%s", i, len(rec.Packages), want, again.stdout)
		}
		stream, err := os.ReadFile(filepath.Join(dir, out, ci.StreamFile))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(stream), "(cached)"); got < len(rec.Packages) {
			t.Fatalf("shard %d stream shows %d cached packages, want %d:\n%s", i, got, len(rec.Packages), stream)
		}
	}
}

func TestCIPlanAffectedNarrowsAPackageEditToItsImportersWhenTheSelectionIsForced(t *testing.T) {
	dir := cacheRepo(t, cacheProject)
	base := headSHA(t, dir)
	env := newEnv(t, dir)

	cacheEdit(t, dir, "app")
	forced := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--affected", "--base", base, "--force-selection")
	if units := planUnits(readPlan(t, dir)); !slices.Equal(units, []string{cacheModule + "app"}) {
		t.Fatalf("an edit of a package nothing imports must plan that package alone: %v\n%s", units, forced.stdout)
	}

	cacheEdit(t, dir, "lib")
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--affected", "--base", base, "--force-selection")
	units := planUnits(readPlan(t, dir))
	slices.Sort(units)
	if !slices.Equal(units, []string{cacheModule + "app", cacheModule + "lib"}) {
		t.Fatalf("an edit of lib must plan lib and its importer app, never the unrelated package: %v", units)
	}
}

func TestCIPlanAffectedSaysWhyItKeptEveryPackage(t *testing.T) {
	trusted := cacheRepo(t, cacheProject)
	base := headSHA(t, trusted)
	cacheEdit(t, trusted, "app")
	plain := mustCLI(t, newEnv(t, trusted), app.ExitOK, "plan", "test", "--shards", "2", "--affected", "--base", base)
	if !strings.Contains(plain.stdout, "every package of task test: selection not trusted yet") || !strings.Contains(plain.stdout, "--force-selection") {
		t.Fatalf("an untrusted selection must say so and name --force-selection:\n%s", plain.stdout)
	}
	if units := planUnits(readPlan(t, trusted)); len(units) != 3 {
		t.Fatalf("an untrusted selection must plan every package: %v", units)
	}

	bare := cacheRepo(t, cacheNoSel)
	base = headSHA(t, bare)
	cacheEdit(t, bare, "app")
	none := mustCLI(t, newEnv(t, bare), app.ExitOK, "plan", "test", "--shards", "2", "--affected", "--base", base)
	if !strings.Contains(none.stdout, "every package of task test: no inputs and no select") {
		t.Fatalf("a step with no select must say it is always affected:\n%s", none.stdout)
	}
}
