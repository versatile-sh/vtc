package playwright

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// WithBins returns environ with every node_modules/.bin from dir up first in PATH, as npx sets it, so a webServer command finds its program when
// Playwright is started without npx.
func WithBins(environ []string, dir string) []string {
	if environ == nil {
		environ = os.Environ()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return environ
	}
	path, _ := lookEnv(environ, "PATH")
	have := filepath.SplitList(path)
	var bins []string
	for d := abs; ; d = filepath.Dir(d) {
		bin := filepath.Join(d, "node_modules", ".bin")
		if info, err := os.Stat(bin); err == nil && info.IsDir() && !slices.Contains(have, bin) {
			bins = append(bins, bin)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if len(bins) == 0 {
		return environ
	}
	out := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	return append(out, "PATH="+strings.Join(append(bins, have...), string(os.PathListSeparator)))
}

func lookEnv(environ []string, key string) (string, bool) {
	value, ok := "", false
	for _, kv := range environ {
		if v, found := strings.CutPrefix(kv, key+"="); found {
			value, ok = v, true
		}
	}
	return value, ok
}
