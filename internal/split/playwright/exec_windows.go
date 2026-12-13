//go:build windows

package playwright

import (
	"os"
	"path/filepath"
	"strings"
)

func pathCandidates(dir, name string) []string {
	base := filepath.Join(dir, name)
	if strings.Contains(name, ".") {
		return []string{base}
	}
	return []string{base + ".exe", base + ".cmd", base + ".bat", base}
}

func executable(info os.FileInfo) bool {
	return !info.IsDir()
}
