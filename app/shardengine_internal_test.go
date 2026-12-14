package app

import (
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/port"
)

func engineTarget(environ ...string) ciTarget {
	return ciTarget{environ: environ}
}

func oneInvocation() ci.Invocation {
	return ci.Invocation{Packages: []string{"m/a", "m/b"}, P: 8}
}

func TestShardCommandRunsThroughTheVxtestEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	got := shardCommand(engineTarget(), oneInvocation(), nil)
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

func TestAShardRunsTheEngineFromTheFirstRunAndGoTestWhenAskedOrSwitchedOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	cache := "XDG_CACHE_HOME=" + t.TempDir()
	cases := map[string]struct {
		target ciTarget
		engine bool
	}{
		"run 1 on an empty cache": {engineTarget(cache), true},
		"run 2 on the same cache": {engineTarget(cache), true},
		"engine go":               {engineTarget(cache, "SHINSOKU_ENGINE=go"), false},
		"engine switched off":     {engineTarget(cache, "SHINSOKU_VXTEST=off"), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := strings.Contains(shardCommand(c.target, oneInvocation(), nil), "-engine=vxtest"); got != c.engine {
				t.Fatalf("engine %v, want %v", got, c.engine)
			}
		})
	}
}
