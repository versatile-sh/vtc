package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const stubGo = `#!/bin/sh
[ "$1" = env ] || exit 2
shift
for name in "$@"; do
  case "$name" in
    GOVERSION) echo "$STUB_GOVERSION" ;;
    GOOS) echo linux ;;
    GOARCH) echo amd64 ;;
    GOAMD64) echo v1 ;;
    CGO_ENABLED) echo 1 ;;
    GOFLAGS) echo "$STUB_GOFLAGS" ;;
    GOMOD) echo "$PWD/go.mod" ;;
    *) echo ;;
  esac
done
`

type keyCase struct {
	goVersion, goFlags, flags, goSum string
}

func depsKey(t *testing.T, c keyCase) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub go is a POSIX shell script")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("the deps cache key script needs bash, which is not on PATH: %v", err)
	}
	script, err := filepath.Abs(filepath.Join("..", "action", "deps-cache", "key.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin, mod := t.TempDir(), t.TempDir()
	writeFiles(t, mod, map[string]string{"go.mod": "module example.com/key\n\ngo 1.21\n", "go.sum": c.goSum})
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(stubGo), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "bash", script)
	cmd.Dir = mod
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_GOVERSION="+c.goVersion, "STUB_GOFLAGS="+c.goFlags, "DEPS_FLAGS="+c.flags, "DEPS_PACKAGES=./...")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("key.sh: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestTheDepsCacheKeyChangesWithWhatChangesTheBuild(t *testing.T) {
	base := keyCase{goVersion: "go1.27.3", flags: "-race", goSum: "example.com/lib v1.0.0 h1:abc=\n"}
	key := depsKey(t, base)
	if again := depsKey(t, base); again != key {
		t.Fatalf("the same inputs gave two keys: %s and %s", key, again)
	}
	if !strings.HasPrefix(key, "vtc-deps-v1-linux-amd64-go1.27.3-") {
		t.Fatalf("key %q does not name the platform and the go version", key)
	}
	for name, c := range map[string]keyCase{
		"go.sum":     {goVersion: base.goVersion, flags: base.flags, goSum: "example.com/lib v1.0.1 h1:def=\n"},
		"flags":      {goVersion: base.goVersion, flags: "-race -tags=fixture", goSum: base.goSum},
		"no flags":   {goVersion: base.goVersion, goSum: base.goSum},
		"go version": {goVersion: "go1.27.4", flags: base.flags, goSum: base.goSum},
		"GOFLAGS":    {goVersion: base.goVersion, goFlags: "-trimpath", flags: base.flags, goSum: base.goSum},
	} {
		if got := depsKey(t, c); got == key {
			t.Errorf("a change of %s kept the key %s", name, key)
		}
	}
}
