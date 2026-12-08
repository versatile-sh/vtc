//go:build unix

package playwright

import (
	"os"
	"path/filepath"
)

func pathCandidates(dir, name string) []string {
	return []string{filepath.Join(dir, name)}
}

func executable(info os.FileInfo) bool {
	return !info.IsDir() && info.Mode()&0o111 != 0
}
