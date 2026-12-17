package playwright

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	configNames  = []string{"playwright.config.ts", "playwright.config.mts", "playwright.config.cts", "playwright.config.js", "playwright.config.mjs", "playwright.config.cjs"}
	fixedPort    = regexp.MustCompile(`(?:localhost|127\.0\.0\.1|\[::1\]|0\.0\.0\.0):\d{2,5}|\bport\s*:\s*\d{2,5}`)
	reuseFalse   = regexp.MustCompile(`reuseExistingServer\s*:\s*false\b`)
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`(?m)(^|\s)//.*$`)
)

// FixedPortServer is a webServer of a Playwright config whose port two runs of one checkout would both want.
type FixedPortServer struct {
	File string
	Line int
}

// FindFixedPortServer reports a webServer of the Playwright config in dir that pins a port, by the text of the config with comments blanked.
// reuseExistingServer does not make it safe: runs that start together all find the port free, and the owner of a reused server may end first.
func FindFixedPortServer(dir string) (FixedPortServer, bool) {
	return findServer(dir, fixedPort.MatchString)
}

// FindServer is FindFixedPortServer for runs that share one environment, whose webServer wants the same port however the config computes it.
func FindServer(dir string) (FixedPortServer, bool) {
	return findServer(dir, func(string) bool { return true })
}

func findServer(dir string, shared func(config string) bool) (FixedPortServer, bool) {
	for _, name := range configNames {
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, name)))
		if err != nil {
			continue
		}
		text := withoutComments(string(raw))
		if !strings.Contains(text, "webServer") || !shared(text) {
			return FixedPortServer{}, false
		}
		lines := strings.Split(text, "\n")
		for _, at := range []func(string) bool{reuseFalse.MatchString, func(l string) bool { return strings.Contains(l, "webServer") }} {
			if i := slices.IndexFunc(lines, at); i >= 0 {
				return FixedPortServer{File: name, Line: i + 1}, true
			}
		}
	}
	return FixedPortServer{}, false
}

func withoutComments(text string) string {
	text = blockComment.ReplaceAllStringFunc(text, func(c string) string { return strings.Repeat("\n", strings.Count(c, "\n")) })
	return lineComment.ReplaceAllString(text, "$1")
}
