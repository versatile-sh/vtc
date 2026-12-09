package gitrepo

import (
	"path/filepath"
	"strings"
)

// Branch returns the branch HEAD of the repository holding dir points at, read from its HEAD file without starting git;
// "" on a detached HEAD, outside a repository or when HEAD cannot be read.
func Branch(dir string) string {
	loc, err := discover(dir)
	if err != nil {
		return ""
	}
	data, err := readFile(filepath.Join(loc.gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	name, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "ref: refs/heads/")
	if !ok || strings.ContainsAny(name, "\n\r") {
		return ""
	}
	return name
}
