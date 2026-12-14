package vxengine_test

import (
	"runtime"
	"testing"

	"github.com/versatile-sh/vtc/internal/vxengine"
)

func TestTheEngineIsSelectedFromTheFirstRunOnAnEmptyCacheUnlessGoOrOffIsAsked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the in-process engine is off on Windows")
	}
	cases := map[string]struct {
		extra  string
		engine bool
	}{
		"empty cache":       {"", true},
		"engine asked":      {"SHINSOKU_ENGINE=vxtest", true},
		"go asked":          {"SHINSOKU_ENGINE=go", false},
		"engine switch off": {"SHINSOKU_VXTEST=off", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			environ := []string{"XDG_CACHE_HOME=" + t.TempDir(), c.extra}
			if got := vxengine.Selected(environ); got != c.engine {
				t.Fatalf("selected %v, want %v", got, c.engine)
			}
		})
	}
}
