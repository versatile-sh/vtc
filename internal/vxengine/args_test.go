package vxengine_test

import (
	"runtime"
	"slices"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

func TestTheEngineTakesOnlyWhatItCanRunAsGoTestWould(t *testing.T) {
	r := vxengine.Request{Binary: "/bin/vxtest", Dir: "/m", Environ: []string{"PATH=/bin"}, Cache: "/c"}
	for _, c := range []struct {
		words []string
		ok    bool
	}{
		{[]string{"-json", "-count=1", "-race", "-timeout", "75m", "m/a"}, true},
		{[]string{"-json", "-run", "^T$", "-tags=x", "m/a", "m/b"}, true},
		{[]string{"-count=1", "m/a"}, false},
		{[]string{"-json", "-count=2", "m/a"}, false},
		{[]string{"-json", "-v", "m/a"}, false},
		{[]string{"-json", "-cover", "m/a"}, false},
		{[]string{"-json", "-covermode=atomic", "m/a"}, false},
		{[]string{"-json", "-coverpkg=./...", "m/a"}, false},
		{[]string{"-json", "-coverprofile=/t/c.out", "m/a"}, false},
		{[]string{"-json", "-failfast", "m/a"}, false},
		{[]string{"-json", "-p", "0", "m/a"}, false},
		{[]string{"-json", "m/a", "-run", "x"}, false},
		{[]string{"-json", "-run"}, false},
		{[]string{"-json"}, false},
	} {
		r.Args = c.words
		args, ok := vxengine.Args(r)
		if ok != c.ok {
			t.Fatalf("%q: engine %v, want %v", c.words, ok, c.ok)
		}
		if ok && (!slices.Contains(args, "-all") || !slices.Contains(args, "--")) {
			t.Fatalf("%q: vxtest args %q run a selection", c.words, args)
		}
	}
	r.Args = []string{"-json", "-count=1", "m/a", "m/b"}
	want := []string{"-all", "-no-config", "-remote=", "-build", "native", "-cache", "/c", "m/a", "m/b", "--", "-json", "-count=1"}
	if args, ok := vxengine.Args(r); !ok || !slices.Equal(args, want) {
		t.Fatalf("args %q (%v), want %q", args, ok, want)
	}
	for name, rr := range map[string]vxengine.Request{
		"no binary": {Dir: "/m", Args: r.Args, Cache: "/c"},
		"no cache":  {Binary: "/bin/vxtest", Dir: "/m", Args: r.Args},
		"GOFLAGS":   {Binary: "/bin/vxtest", Dir: "/m", Args: r.Args, Environ: []string{"GOFLAGS=-mod=mod"}, Cache: "/c"},
	} {
		if _, ok := vxengine.Args(rr); ok {
			t.Fatalf("%s: the engine must fall back to go test", name)
		}
	}
}

func TestTheEngineRunsInProcessWhenThereIsNoBinaryAndOnlyThen(t *testing.T) {
	r := vxengine.Request{Dir: "/m", Environ: []string{"PATH=/bin"}, Cache: "/c", Args: []string{"-json", "m/a"}}
	if _, ok := vxengine.Args(r); ok {
		t.Fatal("a request with no binary and no in-process permission took the engine")
	}
	r.InProcess = true
	if _, ok := vxengine.Args(r); !ok {
		t.Fatal("a request allowed in process was refused")
	}
	if got, want := vxengine.InProcessAllowed(nil), runtime.GOOS != "windows"; got != want {
		t.Fatalf("in process by default is %v on %s, want %v: the pinned vxc recovers goroutine panics", got, runtime.GOOS, want)
	}
	if got, want := vxengine.InProcessAllowed([]string{vxengine.InProcessVar + "=on"}), runtime.GOOS != "windows"; got != want {
		t.Fatalf("in process with %s=on is %v on %s, want %v", vxengine.InProcessVar, got, runtime.GOOS, want)
	}
	if vxengine.InProcessAllowed([]string{vxengine.InProcessVar + "=on", vxengine.Override + "=off"}) {
		t.Fatalf("in process is allowed with %s=off", vxengine.Override)
	}
}
