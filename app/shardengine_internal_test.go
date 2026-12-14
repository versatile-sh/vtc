package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/vxengine"
	"github.com/versatile-sh/vtc/port"
)

func engineTarget(environ ...string) ciTarget {
	return ciTarget{environ: environ}
}

func warmEngineTarget(t *testing.T, environ ...string) ciTarget {
	t.Helper()
	cache := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cache, "shinsoku", "vxtest"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "shinsoku", "vxtest", "entry"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return engineTarget(append([]string{"XDG_CACHE_HOME=" + cache}, environ...)...)
}

func oneInvocation() ci.Invocation {
	return ci.Invocation{Packages: []string{"m/a", "m/b"}, P: 8}
}

func TestShardCommandRunsThroughTheVxtestEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	got := shardCommand(warmEngineTarget(t), oneInvocation(), nil)
	if !strings.Contains(got, " go-test -engine=vxtest -json ") || !strings.HasSuffix(got, " -p 8 m/a m/b") {
		t.Fatalf("command %q does not run the shard through shinsoku go-test -engine=vxtest with its -p and packages", got)
	}
}

func TestShardCommandStaysOnGoTestWhenTheEngineIsOffOrPinned(t *testing.T) {
	cases := map[string]ciTarget{
		"the environment picks go": engineTarget("SHINSOKU_ENGINE=go"),
		"the step pins engine go":  {step: port.Step{Split: &port.Split{Options: map[string][]string{"engine": {"go"}}}}},
		"binaries were built":      {built: "/tmp/build"},
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(shardCommand(target, oneInvocation(), nil), "-engine=vxtest") {
				t.Fatal("the shard ran through the vxtest engine")
			}
		})
	}
}

func TestACoverageShardStaysOnGoTestBecauseTheEngineIsSlowerThere(t *testing.T) {
	got := shardCommand(engineTarget(), oneInvocation(), []string{"-coverprofile=/t/cover-0.out"})
	if strings.Contains(got, "-engine=vxtest") || !strings.HasPrefix(got, "go test -json ") || !strings.Contains(got, " -coverprofile=/t/cover-0.out ") {
		t.Fatalf("command %q must run the coverage shard through go test with its profile", got)
	}
}

func TestAShardOnAnEmptyEngineCacheRunsGoTestUnlessTheEngineIsAsked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	cold := t.TempDir()
	cases := map[string]struct {
		target ciTarget
		engine bool
	}{
		"empty cache":               {engineTarget("XDG_CACHE_HOME=" + cold), false},
		"empty cache, engine asked": {engineTarget("XDG_CACHE_HOME="+cold, "SHINSOKU_ENGINE=vxtest"), true},
		"empty cache, step pins it": {ciTarget{environ: []string{"XDG_CACHE_HOME=" + cold}, step: port.Step{Split: &port.Split{Options: map[string][]string{"engine": {"vxtest"}}}}}, true},
		"kept cache":                {warmEngineTarget(t), true},
		"kept cache, engine go":     {warmEngineTarget(t, "SHINSOKU_ENGINE=go"), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := strings.Contains(shardCommand(c.target, oneInvocation(), nil), "-engine=vxtest"); got != c.engine {
				t.Fatalf("engine %v, want %v", got, c.engine)
			}
		})
	}
}

func TestAShardSequenceOnAFreshRunnerStartsTheEngineFromTheSecondRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	target := engineTarget("XDG_CACHE_HOME=" + t.TempDir())
	for run, engine := range []bool{false, true, true} {
		for call := 0; call < 3; call++ {
			if got := strings.Contains(shardCommand(target, oneInvocation(), nil), "-engine=vxtest"); got != engine {
				t.Fatalf("run %d call %d: engine %v, want %v", run+1, call+1, got, engine)
			}
		}
		vxengine.EndRun()
	}
}
