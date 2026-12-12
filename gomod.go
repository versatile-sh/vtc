// Package shinsoku holds what the build knows about itself: the module versions of its own go.mod.
package shinsoku

import (
	_ "embed"
	"runtime/debug"
	"strings"
)

//go:embed go.mod
var goMod string

// ModuleVersion is the version of the module at path that this build links: from the build information, else from the
// embedded go.mod, and "unknown" only when neither lists it.
func ModuleVersion(path string) string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == path && d.Version != "" {
				return d.Version
			}
		}
	}
	for _, line := range strings.Split(goMod, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) >= 2 && f[0] == path:
			return f[1]
		case len(f) >= 3 && f[0] == "require" && f[1] == path:
			return f[2]
		}
	}
	return "unknown"
}
