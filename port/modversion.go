package port

import "runtime/debug"

// GoModVersions are the versions of go.mod for the modules whose version names a selector, used when the build information lacks them.
var GoModVersions = map[string]string{
	"github.com/versatile-sh/vxc/test": "v0.4.1-0.20261212063542-b728056c0d49",
}

// ModuleVersion is the version of the module at path that this build links: from the build information, else GoModVersions,
// and "unknown" only when neither lists it.
func ModuleVersion(path string) string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, d := range info.Deps {
			if d.Path == path && d.Version != "" {
				return d.Version
			}
		}
	}
	if v, ok := GoModVersions[path]; ok {
		return v
	}
	return "unknown"
}
