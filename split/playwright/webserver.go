package playwright

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	configNames    = []string{"playwright.config.ts", "playwright.config.mts", "playwright.config.cts", "playwright.config.js", "playwright.config.mjs", "playwright.config.cjs"}
	fixedPort      = regexp.MustCompile(`(?:localhost|127\.0\.0\.1|\[::1\]|0\.0\.0\.0):\d{2,5}|\bport\s*:\s*\d{2,5}`)
	reuseFalse     = regexp.MustCompile(`reuseExistingServer\s*:\s*false\b`)
	reuseMentioned = regexp.MustCompile(`reuseExistingServer\b`)
)

// FixedPortServer is a webServer of a Playwright config that pins a port and does not reuse a server already on it.
type FixedPortServer struct {
	File string
	Line int
}

// FindFixedPortServer reads the Playwright config in dir and reports a webServer that pins a port with reuseExistingServer false
// (or without it, which is false). It reads the text, so a port computed at run time or a config in another file is not seen.
func FindFixedPortServer(dir string) (FixedPortServer, bool) {
	for _, name := range configNames {
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(dir, name)))
		if err != nil {
			continue
		}
		text := string(raw)
		if !strings.Contains(text, "webServer") || !fixedPort.MatchString(text) {
			return FixedPortServer{}, false
		}
		lines := strings.Split(text, "\n")
		for i, l := range lines {
			if reuseFalse.MatchString(l) {
				return FixedPortServer{File: name, Line: i + 1}, true
			}
		}
		if reuseMentioned.MatchString(text) {
			return FixedPortServer{}, false
		}
		for i, l := range lines {
			if strings.Contains(l, "webServer") {
				return FixedPortServer{File: name, Line: i + 1}, true
			}
		}
		return FixedPortServer{}, false
	}
	return FixedPortServer{}, false
}
