package app_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func TestAnUnsplitGoTestStepIsStoredAndServedOnAnIdenticalTree(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"shinsoku.yml":          fixtureGateYML,
		"go.mod":                "module example.com/fixture\n\ngo 1.21\n",
		".gitignore":            ".shinsoku/\n",
		"NOTES.md":              "notes\n",
		"reader/testdata/x.txt": "ok\n",
		"reader/reader.go":      "package reader\n",
		"reader/reader_test.go": strings.Replace(fixtureTest, "%q", `"testdata/x.txt"`, 1),
	})
	git(t, dir, "init", "-q", "-b", "main")
	commitChange(t, dir, "init")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	for i, want := range []string{"", "shadow/passed", "served/cached"} {
		if i == 1 {
			writeFiles(t, dir, map[string]string{"NOTES.md": "notes, edited\n"})
			commitChange(t, dir, "notes")
		}
		r := cli(t, env, "run", "--json")
		rep := runReport(t, r)
		if !strings.Contains(r.stderr, "runs unsplit as one go test") {
			t.Fatalf("the step must run unsplit as one shard\n%s", r.stderr)
		}
		got := shardStatuses(rep)
		if r.code != app.ExitOK || rep.Cache == nil || len(got) != 1 {
			t.Fatalf("run: exit %d, cache %+v, shards %v\n%s", r.code, rep.Cache, got, r.stderr)
		}
		if want == "" {
			if rep.Cache.Stored == 0 {
				t.Fatalf("first run stored nothing (%q): a passed unsplit step must be stored\n%s", rep.Cache.NotStored, r.stderr)
			}
			continue
		}
		for id, d := range got {
			if d != want {
				t.Fatalf("run %d: %s is %s, want %s\n%s", i+1, id, d, want, r.stderr)
			}
		}
	}
}
