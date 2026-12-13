package jest

import (
	"os"
	"path/filepath"
)

// Launcher is how a Jest process starts: Argv runs Jest and Path lists the node_modules/.bin folders npx would add to PATH.
type Launcher struct {
	Argv []string
	Path []string
}

// Launch finds node_modules/jest/bin/jest.js in dir or an ancestor and runs it under node with no npx process;
// with no such script it falls back to npx jest.
func Launch(dir string) Launcher {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Launcher{Argv: []string{"npx", "jest"}}
	}
	var bins []string
	for d := abs; ; d = filepath.Dir(d) {
		mods := filepath.Join(d, "node_modules")
		if info, err := os.Stat(filepath.Join(mods, ".bin")); err == nil && info.IsDir() {
			bins = append(bins, filepath.Join(mods, ".bin"))
		}
		script := filepath.Join(mods, "jest", "bin", "jest.js")
		if info, err := os.Stat(script); err == nil && !info.IsDir() {
			return Launcher{Argv: []string{"node", script}, Path: bins}
		}
		if filepath.Dir(d) == d {
			return Launcher{Argv: []string{"npx", "jest"}}
		}
	}
}
