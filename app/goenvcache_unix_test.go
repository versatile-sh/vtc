//go:build unix

package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeToolchain(t *testing.T, version, counter string) string {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho run >> '" + counter + "'\nprintf '{\"GOVERSION\":\"" + version + "\"}\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func goEnvVersion(t *testing.T, env Env) string {
	t.Helper()
	out, err := goEnvOutput(t.Context(), env, nil)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]string
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	return v["GOVERSION"]
}

func runsOf(t *testing.T, counter string) int {
	t.Helper()
	data, err := os.ReadFile(counter)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "run\n")
}

func shimEnv(t *testing.T, pathDir string) Env {
	t.Helper()
	path := pathDir + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin"
	t.Setenv("PATH", path)
	return Env{Dir: t.TempDir(), Cache: t.TempDir(), Environ: []string{"PATH=" + path, "HOME=" + t.TempDir(), "GOFLAGS="}}
}

func TestAVersionManagerShimSwitchingToolchainsIsAskedAgain(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	first := fakeToolchain(t, "go1.27.3", counter)
	second := fakeToolchain(t, "go1.27.4", counter)
	config := filepath.Join(t.TempDir(), "config")
	shims := t.TempDir()
	shim := "#!/bin/sh\nexec \"$(cat '" + config + "')/bin/go\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shims, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	env := shimEnv(t, shims)
	if err := os.WriteFile(config, []byte(first), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := goEnvVersion(t, env); got != "go1.27.3" {
		t.Fatalf("first toolchain: %s", got)
	}
	if err := os.WriteFile(config, []byte(second), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := goEnvVersion(t, env); got != "go1.27.4" {
		t.Fatalf("the shim now runs go1.27.4 but the go env answer says %s, so the pass key would not change", got)
	}
}

func TestAGoLinkedIntoPathIsCachedOnItsRealToolchain(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	links := t.TempDir()
	if err := os.Symlink(filepath.Join(root, "bin", "go"), filepath.Join(links, "go")); err != nil {
		t.Fatal(err)
	}
	env := shimEnv(t, links)
	if goEnvVersion(t, env) != "go1.27.3" || goEnvVersion(t, env) != "go1.27.3" {
		t.Fatal("wrong version")
	}
	if n := runsOf(t, counter); n != 1 {
		t.Fatalf("go ran %d times; the second answer must come from the cache", n)
	}
	before, ok := goEnvKey(env, nil)
	if !ok {
		t.Fatal("a link to a toolchain's go was not cached")
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("go1.27.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, ok := goEnvKey(env, nil)
	if !ok || after == before {
		t.Fatal("a new VERSION of the linked toolchain left the key unchanged")
	}
	goEnvVersion(t, env)
	if n := runsOf(t, counter); n != 2 {
		t.Fatalf("go ran %d times; a new key must ask go again", n)
	}
}

func TestAGOROOTOtherThanTheToolchainOnPathIsNotCached(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchain(t, "go1.27.3", counter)
	other := fakeToolchain(t, "go1.27.4", counter)
	env := shimEnv(t, filepath.Join(root, "bin"))
	if _, ok := goEnvKey(env, nil); !ok {
		t.Fatal("the toolchain on PATH was not cached")
	}
	env.Environ = append(env.Environ, "GOROOT="+other)
	if _, ok := goEnvKey(env, nil); ok {
		t.Fatal("a GOROOT that is not the toolchain of the go on PATH was cached")
	}
}
