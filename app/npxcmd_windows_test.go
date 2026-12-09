//go:build windows

package app_test

import (
	"os"
	"path/filepath"
)

func writeNpxCmd(bin, self string) error {
	cmd := "@echo off\r\nset " + fakeNpxEnv + "=1\r\n\"" + self + "\" %*\r\n"
	return os.WriteFile(filepath.Join(bin, "npx.cmd"), []byte(cmd), 0o644)
}
