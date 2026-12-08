//go:build windows

package app_test

import (
	"os"
	"path/filepath"
	"strings"
)

func hostPath(p string) string {
	s := filepath.ToSlash(strings.TrimSpace(p))
	switch {
	case strings.HasPrefix(s, "/tmp/"):
		return filepath.Join(os.TempDir(), filepath.FromSlash(strings.TrimPrefix(s, "/tmp/")))
	case len(s) >= 4 && s[0] == '/' && s[2] == '/' && letter(s[1]):
		return filepath.Join(strings.ToUpper(s[1:2])+`:\`, filepath.FromSlash(s[3:]))
	default:
		return p
	}
}

func letter(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
