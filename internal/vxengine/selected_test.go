package vxengine_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

func TestTheEngineIsSelectedByDefaultOnlyOnAKeptCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	cache := t.TempDir()
	environ := []string{"XDG_CACHE_HOME=" + cache}
	if vxengine.Selected(environ) {
		t.Fatal("selected on an empty cache")
	}
	if !vxengine.Selected(append(environ, "SHINSOKU_ENGINE=vxtest")) {
		t.Fatal("not selected although asked for")
	}
	dir := vxengine.CacheDir(environ)
	if dir != filepath.Join(cache, "shinsoku", "vxtest") {
		t.Fatalf("cache dir %q", dir)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if vxengine.Selected(environ) {
		t.Fatal("selected on an empty cache directory")
	}
	if err := os.WriteFile(filepath.Join(dir, "entry"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !vxengine.Selected(environ) || vxengine.Selected(append(environ, "SHINSOKU_ENGINE=go")) {
		t.Fatal("a kept cache selects the engine unless go is asked for")
	}
}

func TestTheFirstRunOnAnEmptyCacheLeavesTheMarkerThatStartsTheEngineNext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	environ := []string{"XDG_CACHE_HOME=" + t.TempDir()}
	for call := 0; call < 3; call++ {
		if vxengine.Auto(environ) {
			t.Fatalf("call %d of the first run started the engine on an empty cache", call+1)
		}
	}
	vxengine.EndRun()
	if !vxengine.Warm(vxengine.CacheDir(environ)) {
		t.Fatal("the first run left no marker")
	}
	for run := 2; run <= 3; run++ {
		if !vxengine.Auto(environ) {
			t.Fatalf("run %d must start the engine", run)
		}
		vxengine.EndRun()
	}
}

func TestARunThatKeepsTheEngineOffLeavesNoMarker(t *testing.T) {
	for name, extra := range map[string]string{"go asked": "SHINSOKU_ENGINE=go", "engine switched off": "SHINSOKU_VXTEST=off"} {
		environ := []string{"XDG_CACHE_HOME=" + t.TempDir(), extra}
		if vxengine.Auto(environ) || vxengine.Warm(vxengine.CacheDir(environ)) {
			t.Fatalf("%s: the run started the engine or left a marker", name)
		}
	}
}
