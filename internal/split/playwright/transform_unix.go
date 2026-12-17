//go:build unix

package playwright

import (
	"os"
	"path/filepath"
	"strconv"
)

func transformDir(temp string) string {
	return filepath.Join(temp, "playwright-transform-cache-"+strconv.Itoa(os.Geteuid()))
}
