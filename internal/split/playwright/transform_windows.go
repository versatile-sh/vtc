//go:build windows

package playwright

import "path/filepath"

func transformDir(temp string) string {
	return filepath.Join(temp, "playwright-transform-cache")
}
