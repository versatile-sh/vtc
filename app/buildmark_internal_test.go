package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/schema"
)

func markEnv(t *testing.T, module string, extra ...string) Env {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+module+"\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	return Env{Now: time.Now, Dir: dir, Environ: append(environ, extra...), Temp: t.TempDir(), Cache: t.TempDir()}
}

func ranGoTest() schema.Report {
	return schema.Report{Steps: []schema.StepRun{{ID: "test#01", Splitter: "gotest", Status: schema.StatusPassed}}}
}

func TestACacheHoldsNothingOfThisModuleUntilItsGoTestRan(t *testing.T) {
	cache := t.TempDir()
	for _, name := range []string{"00", "40", "80", "c0"} {
		if err := os.MkdirAll(filepath.Join(cache, name), 0o750); err != nil {
			t.Fatal(err)
		}
		for i := range 50 {
			if err := os.WriteFile(filepath.Join(cache, name, name+string(rune('a'+i%26))+string(rune('a'+i/26))+"-a"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	env := markEnv(t, "example.com/one", "GOCACHE="+cache)
	first := readBuildMark(context.Background(), env)
	if first.warm || first.file != filepath.Join(cache, builtMarkFile) {
		t.Fatalf("a cache full of other entries: %+v, want cold with its marker file named", first)
	}
	first.record(schema.Report{Steps: []schema.StepRun{{ID: "x", Splitter: "gotest", Status: schema.StatusSkipped}}})
	first.record(schema.Report{Steps: []schema.StepRun{{ID: "x", Splitter: "gotest", Status: schema.StatusPassed, ReusedFrom: "run"}}})
	if readBuildMark(context.Background(), env).warm {
		t.Fatal("a step that did not run go test marked the cache")
	}
	first.record(ranGoTest())
	if !readBuildMark(context.Background(), env).warm {
		t.Fatal("the cache of a module whose go test ran must read warm")
	}
	if readBuildMark(context.Background(), markEnv(t, "example.com/two", "GOCACHE="+cache)).warm {
		t.Fatal("another module's mark made this module warm")
	}
}

func TestTheBuildMarkFollowsGoEnvForTheCacheFolder(t *testing.T) {
	cache := t.TempDir()
	goenv := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(goenv, []byte("GOCACHE="+cache+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := markEnv(t, "example.com/one", "GOCACHE=", "GOENV="+goenv)
	if got := readBuildMark(context.Background(), env).file; got != filepath.Join(cache, builtMarkFile) {
		t.Fatalf("marker file %q, want it inside the GOCACHE that go env -w set (%s)", got, cache)
	}
}

func TestNoBuildMarkWithoutAnUsableCache(t *testing.T) {
	for name, env := range map[string]Env{
		"off":      markEnv(t, "example.com/one", "GOCACHE=off"),
		"relative": markEnv(t, "example.com/one", "GOCACHE=go-build"),
	} {
		if m := readBuildMark(context.Background(), env); m.file != "" || m.warm {
			t.Fatalf("%s: %+v, want no marker", name, m)
		}
	}
}

func TestModulePathReadsTheModuleLine(t *testing.T) {
	for text, want := range map[string]string{
		"module example.com/a\n":                        "example.com/a",
		"// c\nmodule   example.com/b // note\ngo 1.21": "example.com/b",
		"module \"example.com/c\"\n":                    "example.com/c",
		"modulex example.com/d\n":                       "",
		"go 1.21\n":                                     "",
	} {
		file := filepath.Join(t.TempDir(), "go.mod")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := modulePath(file); got != want {
			t.Fatalf("modulePath(%q) = %q, want %q", text, got, want)
		}
	}
}
