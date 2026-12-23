package spec

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	displayEnv    = "XVFB_DISPLAY_NUM"
	configHomeEnv = "XDG_CONFIG_HOME"
	cypressHome   = "Cypress"
)

// CypressApart returns the variables that keep a Cypress on Linux apart from the others of its project: it picks an X display itself, and
// keeps the files it builds in a folder of results, which links to all else that programs find in the one that variable names.
func CypressApart(results string, variable func(name string) string) (map[string]string, error) {
	shared, own := variable(configHomeEnv), filepath.Join(results, "config-home")
	if !filepath.IsAbs(shared) {
		shared = filepath.Join(variable("HOME"), ".config")
	}
	if err := os.Mkdir(own, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(shared)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if e.Name() == cypressHome {
			continue
		}
		if err := os.Symlink(filepath.Join(shared, e.Name()), filepath.Join(own, e.Name())); err != nil {
			return nil, err
		}
	}
	return map[string]string{displayEnv: "", configHomeEnv: own}, nil
}
