package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func goEnvFixture(t *testing.T) (Env, string) {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	dir := filepath.Join(root, "proj")
	for _, d := range []string{bin, dir, filepath.Join(root, "cfg"), filepath.Join(root, "src", "runtime"), filepath.Join(root, "pkg", "tool")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, exe("go")), []byte("\x7fELF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, exe("gcc")), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("go1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Dir: dir, Environ: []string{"PATH=" + bin, "HOME=" + root, "AppData=" + root, "GOFLAGS=-v", "CGO_ENABLED=1", "CC=gcc", "OTHER=1"}}
	return env, root
}

func keyOf(env Env, extra map[string]string) string {
	key, ok := goEnvKey(env, extra)
	if !ok {
		return "not cached"
	}
	return key
}

func TestTheGoEnvAnswerIsAskedAgainWhenAnyKeyChanges(t *testing.T) {
	env, root := goEnvFixture(t)
	base := keyOf(env, nil)
	if keyOf(env, nil) != base {
		t.Fatal("the same inputs gave two keys")
	}
	withEnv := func(kv ...string) Env {
		e := env
		e.Environ = append(append([]string{}, env.Environ...), kv...)
		return e
	}
	touch := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name  string
		key   func() string
		stays bool
	}{
		{"a GOFLAGS value", func() string { return keyOf(withEnv("GOFLAGS=-x"), nil) }, false},
		{"a CGO value", func() string { return keyOf(withEnv("CGO_CFLAGS=-O3"), nil) }, false},
		{"GOROOT", func() string { return keyOf(withEnv("GOROOT=/elsewhere"), nil) }, false},
		{"CC", func() string { return keyOf(withEnv("CC=clang"), nil) }, false},
		{"CXX", func() string { return keyOf(withEnv("CXX=clang++"), nil) }, false},
		{"AR", func() string { return keyOf(withEnv("AR=llvm-ar"), nil) }, false},
		{"PKG_CONFIG", func() string { return keyOf(withEnv("PKG_CONFIG=pkgconf"), nil) }, false},
		{"FC", func() string { return keyOf(withEnv("FC=gfortran"), nil) }, false},
		{"GCCGO", func() string { return keyOf(withEnv("GCCGO=gccgo-14"), nil) }, false},
		{"PATH", func() string {
			return keyOf(withEnv("PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+filepath.Join(root, "proj")), nil)
		}, false},
		{"a step env value", func() string { return keyOf(env, map[string]string{"GOOS": "plan9"}) }, false},
		{"XDG_CACHE_HOME, the base of the default GOCACHE", func() string { return keyOf(withEnv("XDG_CACHE_HOME=/elsewhere"), nil) }, false},
		{"a step env XDG_CACHE_HOME", func() string { return keyOf(env, map[string]string{"XDG_CACHE_HOME": "/elsewhere"}) }, false},
		{"LocalAppData, the base of the default GOCACHE on Windows", func() string { return keyOf(withEnv("LocalAppData=/elsewhere"), nil) }, false},
		{"an unrelated variable", func() string { return keyOf(withEnv("OTHER=2"), nil) }, true},
		{"the go binary stat", func() string {
			touch(filepath.Join(root, "bin", exe("go")), "\x7fELF new\n")
			return keyOf(env, nil)
		}, false},
		{"the VERSION of the toolchain", func() string {
			touch(filepath.Join(root, "VERSION"), "go1.0.1\n")
			return keyOf(env, nil)
		}, false},
		{"the cc binary stat", func() string {
			touch(filepath.Join(root, "bin", exe("gcc")), "#!/bin/sh\n# new\n")
			return keyOf(env, nil)
		}, false},
		{"the user config file", func() string {
			f := userGoEnv(map[string]string{"HOME": root, "AppData": root})
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			touch(f, "GOFLAGS=-n\n")
			return keyOf(env, nil)
		}, false},
		{"the GOENV file", func() string {
			f := filepath.Join(root, "cfg", "env")
			touch(f, "GOFLAGS=-n\n")
			return keyOf(withEnv("GOENV="+f), nil)
		}, false},
		{"a go.mod above the directory", func() string { touch(filepath.Join(root, "go.mod"), "module m\n"); return keyOf(env, nil) }, false},
		{"a go.work above the directory", func() string { touch(filepath.Join(root, "go.work"), "go 1.22\n"); return keyOf(env, nil) }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := c.key()
			if c.stays && got != base {
				t.Fatalf("%s changed the key", c.name)
			}
			if !c.stays && got == base {
				t.Fatalf("%s left the key unchanged: a stale answer would be served", c.name)
			}
			base = keyOf(env, nil)
		})
	}
}

func TestTheGoEnvKeyOfAFreshCheckoutWithTheSameFilesStaysTheSame(t *testing.T) {
	env, root := goEnvFixture(t)
	config := userGoEnv(map[string]string{"HOME": root, "AppData": root})
	files := []string{filepath.Join(root, "go.mod"), filepath.Join(env.Dir, "go.work"), filepath.Join(root, "go.env"), config}
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("go 1.22\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := keyOf(env, nil)
	later := time.Now().Add(time.Hour)
	for _, f := range files {
		if err := os.WriteFile(f, []byte("go 1.22\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, later, later); err != nil {
			t.Fatal(err)
		}
		if got := keyOf(env, nil); got != base {
			t.Fatalf("%s rewritten with the same bytes and a new mtime changed the key: a fresh checkout would miss", f)
		}
	}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("go 1.23\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, later, later); err != nil {
			t.Fatal(err)
		}
		got := keyOf(env, nil)
		if got == base {
			t.Fatalf("%s with new bytes and the same mtime left the key unchanged: a stale answer would be served", f)
		}
		base = got
	}
}

func TestACachedGoEnvAnswerIsServedWithoutRunningGo(t *testing.T) {
	env, _ := goEnvFixture(t)
	env.Cache = t.TempDir()
	key, ok := goEnvKey(env, nil)
	if !ok {
		t.Fatal("a go binary inside a toolchain was not cached")
	}
	writeGoEnvCache(env, key, []byte(`{"GOARCH":"x"}`))
	out, err := goEnvOutput(t.Context(), env, nil)
	if err != nil || string(out) != `{"GOARCH":"x"}` {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestOnlyANativeGoInsideARealGOROOTIsCached(t *testing.T) {
	cases := map[string]func(root string){
		"a toolchain without src/runtime": func(root string) {
			if err := os.RemoveAll(filepath.Join(root, "src")); err != nil {
				t.Fatal(err)
			}
		},
		"a toolchain without pkg/tool": func(root string) {
			if err := os.RemoveAll(filepath.Join(root, "pkg")); err != nil {
				t.Fatal(err)
			}
		},
		"a go that is a script": func(root string) {
			if err := os.WriteFile(filepath.Join(root, "bin", exe("go")), []byte("#!/bin/sh\nexec go \"$@\"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"an empty go": func(root string) {
			if err := os.WriteFile(filepath.Join(root, "bin", exe("go")), nil, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			env, root := goEnvFixture(t)
			if _, ok := goEnvKey(env, nil); !ok {
				t.Fatal("the full toolchain was not cached")
			}
			change(root)
			if _, ok := goEnvKey(env, nil); ok {
				t.Fatalf("%s was cached: its go env answer could go stale", name)
			}
		})
	}
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}
