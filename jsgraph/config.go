package jsgraph

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
)

// Config holds the settings of one project in root-relative slash paths; empty AppRoots means the whole root, so a
// changed module no test imports runs every test. Without Now the scan cache trusts no stat stamp.
type Config struct {
	Extensions        []string
	Conditions        []string
	MainFields        []string
	ModuleNameMapper  []Mapping
	Roots             []string
	ModuleDirectories []string
	TSConfigs         []string
	Global            []string
	AppRoots          []string
	Ignore            []string
	SkipDirs          []string
	CacheDir          string
	Now               port.Clock
}

// Mapping maps specifiers matching Pattern, a regular expression, to the first Target that resolves.
type Mapping struct {
	Pattern string
	Targets []string
}

var (
	defaultExtensions = []string{"js", "mjs", "cjs", "jsx", "ts", "mts", "cts", "tsx", "json", "node"}
	defaultMainFields = []string{"main", "module"}
	sourceExtensions  = []string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx"}
	leafExtensions    = []string{".json", ".node"}
	lockfiles         = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "pnpm-workspace.yaml", "bun.lock", "bun.lockb", "package.json", ".pnpmfile.cjs", ".yarnrc.yml", ".npmrc"}
	jsToTS            = map[string][]string{".js": {".ts", ".tsx"}, ".jsx": {".tsx"}, ".mjs": {".mts"}, ".cjs": {".cts"}}
	dollarGroup       = regexp.MustCompile(`\$(\d+)`)
)

type mapper struct {
	re      *regexp.Regexp
	targets []string
}

func (m mapper) names(spec string) []string {
	groups := m.re.FindStringSubmatch(spec)
	if groups == nil {
		return nil
	}
	out := make([]string, len(m.targets))
	for i, t := range m.targets {
		out[i] = dollarGroup.ReplaceAllStringFunc(t, func(ref string) string {
			n, err := strconv.Atoi(ref[1:])
			if err != nil || n >= len(groups) {
				return ""
			}
			return groups[n]
		})
	}
	return out
}

type settings struct {
	exts      []string
	conds     []string
	mains     []string
	mappers   []mapper
	roots     []string
	modDirs   []string
	tsconfigs []string
	global    []string
	appRoots  []string
	ignore    []string
	skip      []string
	cacheDir  string
	broken    string
}

func (c Config) settle(root string) (settings, error) {
	s := settings{
		exts:      orDefault(c.Extensions, defaultExtensions),
		conds:     c.Conditions,
		mains:     orDefault(c.MainFields, defaultMainFields),
		modDirs:   orDefault(c.ModuleDirectories, []string{"node_modules"}),
		ignore:    c.Ignore,
		skip:      append([]string{"node_modules", ".git"}, c.SkipDirs...),
		cacheDir:  c.CacheDir,
		tsconfigs: c.TSConfigs,
	}
	for i, e := range s.exts {
		s.exts[i] = strings.TrimPrefix(e, ".")
	}
	var err error
	if s.roots, err = cleanAll(orDefault(c.Roots, []string{"."})); err != nil {
		return s, err
	}
	if s.global, err = cleanAll(c.Global); err != nil {
		return s, err
	}
	if s.appRoots, err = cleanAll(c.AppRoots); err != nil {
		return s, err
	}
	for _, m := range c.ModuleNameMapper {
		re, err := regexp.Compile(m.Pattern)
		if err != nil {
			s.broken = fmt.Sprintf("moduleNameMapper pattern %q is not supported: %v", m.Pattern, err)
			continue
		}
		targets := make([]string, len(m.Targets))
		for i, t := range m.Targets {
			targets[i] = strings.ReplaceAll(t, "<rootDir>", root)
		}
		s.mappers = append(s.mappers, mapper{re, targets})
	}
	return s, nil
}

func orDefault(v, def []string) []string {
	if len(v) == 0 {
		return slices.Clone(def)
	}
	return slices.Clone(v)
}

func cleanAll(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		c := path.Clean(strings.ReplaceAll(p, `\`, "/"))
		if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") {
			return nil, fmt.Errorf("jsgraph: path %q must be relative to the root and inside it", p)
		}
		out = append(out, c)
	}
	return out, nil
}

func (s settings) ignored(rel string) bool {
	for _, g := range s.ignore {
		if dir, ok := strings.CutSuffix(g, "/**"); ok {
			if rel == dir || strings.HasPrefix(rel, dir+"/") {
				return true
			}
			continue
		}
		subject := rel
		if !strings.Contains(g, "/") {
			subject = path.Base(rel)
		}
		if ok, _ := path.Match(g, subject); ok {
			return true
		}
	}
	return false
}

func isSource(rel string) bool {
	return slices.Contains(sourceExtensions, path.Ext(rel))
}

func (s settings) opaqueExt(rel string) bool {
	ext := path.Ext(rel)
	if ext == "" || isSource(rel) || slices.Contains(leafExtensions, ext) {
		return false
	}
	return slices.Contains(s.exts, ext[1:])
}

func isLockfile(rel string) bool {
	return slices.Contains(lockfiles, path.Base(rel))
}

var pinFiles = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb"}

var toolConfigPrefixes = []string{
	"jest.config.", "jest.preset.", "babel.config.", ".babelrc", "playwright.config.", "playwright-ct.config.",
	"vitest.config.", "vitest.workspace.", "vite.config.", "tsconfig", "jsconfig", ".swcrc", "swc.config.",
}

func isToolConfig(rel string) bool {
	base := path.Base(rel)
	for _, p := range toolConfigPrefixes {
		if strings.HasPrefix(base, p) {
			return true
		}
	}
	return false
}

func (s settings) inAppRoot(rel string) bool {
	if len(s.appRoots) == 0 {
		return true
	}
	for _, r := range s.appRoots {
		if r == "." || rel == r || strings.HasPrefix(rel, r+"/") {
			return true
		}
	}
	return false
}
