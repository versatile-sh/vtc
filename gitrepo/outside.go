package gitrepo

import (
	"path/filepath"
	"strings"
)

// Outside lists the files outside dir that reading the repository depends on (configuration, excludes, attributes);
// ok is false unless dir is the top of a plain repository whose .git folder lies inside it.
func Outside(dir string, env []string) ([]string, bool) {
	e := environ(env)
	if !statSupported || checkEnv(e) != nil {
		return nil, false
	}
	loc, err := discover(dir)
	if err != nil {
		return nil, false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || loc.top != real || loc.prefix != "" || loc.gitDir != filepath.Join(real, ".git") || loc.common != loc.gitDir {
		return nil, false
	}
	cfg, err := loadSettings(loc.common, e)
	if err != nil {
		return nil, false
	}
	var files []string
	for _, f := range configFiles(loc.common, e) {
		if f != "" && f != filepath.Join(loc.common, "config") {
			files = append(files, f)
		}
	}
	ex := cfg.excludesFile
	switch {
	case ex == "":
		ex = xdgConfig("ignore", e)
	case strings.HasPrefix(ex, "~/"):
		ex = filepath.Join(e.get("HOME"), ex[2:])
	case !filepath.IsAbs(ex):
		return nil, false
	}
	for _, f := range []string{ex, xdgConfig("attributes", e), "/etc/gitattributes"} {
		if f != "" {
			files = append(files, f)
		}
	}
	return files, true
}
