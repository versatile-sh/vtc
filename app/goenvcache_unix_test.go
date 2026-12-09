//go:build unix

package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeGoSource = `package main

import (
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		os.Exit(2)
	}
	root := filepath.Dir(filepath.Dir(exe))
	version, err := os.ReadFile(filepath.Join(root, "VERSION"))
	if err != nil {
		os.Exit(2)
	}
	counter, err := os.ReadFile(filepath.Join(root, "counter"))
	if err != nil {
		os.Exit(2)
	}
	f, err := os.OpenFile(strings.TrimSpace(string(counter)), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	_, err = f.WriteString("run\n")
	if cerr := f.Close(); err != nil || cerr != nil {
		os.Exit(2)
	}
	os.Stdout.WriteString("{\"GOVERSION\":\"" + strings.TrimSpace(string(version)) + "\"}\n")
}
`

func buildGoSource(t *testing.T, out, source string) {
	t.Helper()
	real, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("building the fake go needs the go tool on PATH: %v", err)
	}
	src := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(src, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), real, "build", "-o", out, src)
	cmd.Dir = filepath.Dir(src)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building the fake go: %v\n%s", err, b)
	}
}

func fakeToolchain(t *testing.T, version, counter string) string {
	t.Helper()
	return fakeToolchainOf(t, version, counter, fakeGoSource)
}

func fakeToolchainOf(t *testing.T, version, counter, source string) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{filepath.Join(root, "bin"), filepath.Join(root, "src", "runtime"), filepath.Join(root, "pkg", "tool")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	buildGoSource(t, filepath.Join(root, "bin", "go"), source)
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "counter"), []byte(counter+"\n"), 0o644); err != nil {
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
	for range 2 {
		if got := goEnvVersion(t, env); got != "go1.27.3" {
			t.Fatalf("version %s", got)
		}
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

func TestARepositoryBinGoNextToItsVersionFileIsAskedAgain(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	first := fakeToolchain(t, "go1.27.3", counter)
	second := fakeToolchain(t, "go1.27.4", counter)
	config := filepath.Join(t.TempDir(), "config")
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "VERSION"), []byte("1.4.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shim := "#!/bin/sh\nexec \"$(cat '" + config + "')/bin/go\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(repo, "bin", "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	env := shimEnv(t, filepath.Join(repo, "bin"))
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
		t.Fatalf("the repository's bin/go now runs go1.27.4 but the go env answer says %s: a stale pass", got)
	}
}

func TestAStepPATHRunsTheGoItsCachedAnswerIsKeyedOn(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "runs")
	process := fakeToolchain(t, "go1.27.3", counter)
	step := fakeToolchain(t, "go1.27.4", counter)
	env := shimEnv(t, filepath.Join(process, "bin"))
	extra := map[string]string{"PATH": filepath.Join(step, "bin") + string(os.PathListSeparator) + "/usr/bin" + string(os.PathListSeparator) + "/bin"}
	for i := range 2 {
		out, err := goEnvOutput(t.Context(), env, extra)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]string
		if err := json.Unmarshal(out, &v); err != nil {
			t.Fatalf("%v: %q", err, out)
		}
		if v["GOVERSION"] != "go1.27.4" {
			t.Fatalf("call %d: the step PATH runs go1.27.4 but go env answered %s, the go of the process PATH, under the step's key", i+1, v["GOVERSION"])
		}
	}
	if got := goEnvVersion(t, env); got != "go1.27.3" {
		t.Fatalf("without the step env the process PATH runs go1.27.3, go env answered %s", got)
	}
	if n := runsOf(t, counter); n != 2 {
		t.Fatalf("go ran %d times; one run per toolchain, the repeat from the cache", n)
	}
}
