package jest

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

func walkStrings(v any, visit func(string)) {
	switch x := v.(type) {
	case string:
		visit(x)
	case []any:
		for _, e := range x {
			walkStrings(e, visit)
		}
	case map[string]any:
		for _, e := range x {
			walkStrings(e, visit)
		}
	}
}

func (p Project) named(root string) []string {
	var decoded map[string]any
	if json.Unmarshal(p.raw, &decoded) != nil {
		return nil
	}
	delete(decoded, "cacheDirectory")
	files := map[string]bool{}
	walkStrings(decoded, func(x string) {
		if !filepath.IsAbs(x) {
			return
		}
		rel, err := under(root, x)
		if err != nil || vendored(rel) {
			return
		}
		if info, err := os.Stat(x); err == nil && info.Mode().IsRegular() {
			files[rel] = true
		}
	})
	return slices.Sorted(maps.Keys(files))
}

// Modules are the project modules the config names, setup files, the configs of Jest and Babel and the files those name by a relative
// path among them, relative to root.
func (p Project) Modules(root string) ([]string, error) {
	var out []string
	for _, f := range p.setup() {
		rel, err := under(root, f)
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	for _, name := range slices.Concat(p.named(root), toolConfigs, jestConfigs) {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); source(name) && err == nil && info.Mode().IsRegular() {
			out = append(out, name)
		}
	}
	inside, outside, err := p.toolParts(root)
	if err != nil {
		return nil, err
	}
	for _, rel := range outside {
		if !strings.HasPrefix(path.Base(rel), "tsconfig") && !babelFile.MatchString(path.Base(rel)) {
			return nil, fmt.Errorf("%s, which the transform uses, is outside the project", rel)
		}
	}
	out = append(out, inside...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

func source(rel string) bool {
	return slices.Contains([]string{".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx"}, filepath.Ext(rel))
}

// IsBabelConfig reports whether rel is a config file of Babel.
func IsBabelConfig(rel string) bool { return babelFile.MatchString(path.Base(rel)) }

// IsConfig reports whether rel is a Jest config file at the root.
func IsConfig(rel string) bool { return slices.Contains(jestConfigs, rel) }
