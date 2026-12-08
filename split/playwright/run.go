package playwright

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

var versionPattern = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// Version runs npx playwright --version and returns the version it prints, such as 1.56.1.
func (t *Tests) Version(ctx context.Context, dir string) (string, error) {
	out, err := t.run.Run(ctx, dir, "npx", "playwright", "--version")
	if err != nil {
		return "", err
	}
	return versionPattern.FindString(string(out)), nil
}

// TestListSupported reports whether the installed Playwright takes --test-list, which it has from 1.56.
// When the version cannot be read it looks for the flag in npx playwright test --help.
func (t *Tests) TestListSupported(ctx context.Context, dir string) (bool, error) {
	v, err := t.Version(ctx, dir)
	if err != nil {
		return false, err
	}
	if v != "" {
		return AtLeast(v, 1, 56), nil
	}
	out, err := t.run.Run(ctx, dir, "npx", "playwright", "test", "--help")
	if err != nil {
		return false, err
	}
	return hasTestList(out), nil
}

// AtLeast reports whether a version such as 1.56.1 is at least major.minor.
func AtLeast(version string, major, minor int) bool {
	m := versionPattern.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a > major || a == major && b >= minor
}

func hasTestList(help []byte) bool {
	const flag = "--test-list"
	s := string(help)
	for {
		i := strings.Index(s, flag)
		if i < 0 {
			return false
		}
		rest := s[i+len(flag):]
		if rest == "" || !isFlagName(rest[0]) {
			return true
		}
		s = rest
	}
}

func isFlagName(c byte) bool {
	return c == '-' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
