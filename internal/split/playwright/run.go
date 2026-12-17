package playwright

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

// Support returns the Playwright version and whether it takes --test-list (from 1.56), reading the version from the listing.
// Only a listing without a version starts npx again: npx playwright --version, then npx playwright test --help.
func (t *Tests) Support(ctx context.Context, dir string, l Listing) (string, bool, error) {
	v := l.Version
	if v == "" {
		var err error
		if v, err = t.Version(ctx, dir); err != nil {
			return "", false, err
		}
	}
	if v != "" {
		return v, AtLeast(v, 1, 56), nil
	}
	out, err := t.run.Run(ctx, dir, "npx", "playwright", "test", "--help")
	if err != nil {
		return "", false, err
	}
	return "", hasTestList(out), nil
}

// InstalledVersion reads the version of the installed @playwright/test from its package.json, up the tree from dir.
func InstalledVersion(dir string) (string, bool) {
	for d := dir; ; {
		for _, pkg := range []string{"@playwright/test", "playwright"} {
			raw, err := os.ReadFile(filepath.Clean(filepath.Join(d, "node_modules", pkg, "package.json")))
			if err != nil {
				continue
			}
			var meta struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(raw, &meta) == nil && versionPattern.MatchString(meta.Version) {
				return versionPattern.FindString(meta.Version), true
			}
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
}

// Installed returns the version of the installed @playwright/test, read from its package.json up the tree from dir.
// It falls back to npx playwright --version when no package.json is found.
func (t *Tests) Installed(ctx context.Context, dir string) (string, error) {
	if v, ok := InstalledVersion(dir); ok {
		return v, nil
	}
	return t.Version(ctx, dir)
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
