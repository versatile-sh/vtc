package cover

import (
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// Place turns a script URL or source-map source into the path a changed file would have: relative to root and slash separated when it is
// an absolute path inside root, else the URL path without its leading dots. Sources inside node_modules are dropped.
func Place(root, ref string) (string, bool) {
	p := ref
	if u, err := url.Parse(ref); err == nil && len(u.Scheme) > 1 {
		p = u.Path
	}
	p = strings.TrimPrefix(filepath.ToSlash(p), "/@fs")
	if len(p) > 3 && p[0] == '/' && p[2] == ':' && p[3] == '/' {
		p = p[1:]
	}
	if p == "" || strings.Contains(p, "/node_modules/") || strings.HasPrefix(p, "node_modules/") {
		return "", false
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(filepath.FromSlash(p)) {
		if rel, err := filepath.Rel(root, filepath.FromSlash(p)); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel), true
		}
	}
	clean := strings.TrimPrefix(path.Clean("/"+p), "/")
	if clean == "" || clean == "." {
		return "", false
	}
	return clean, true
}

// Matches reports whether a recorded id may name the changed file: an id ending in a slash is a directory that holds it, else they are equal, or one is a whole-segment suffix of the other.
// It errs toward matching, which only adds specs.
func Matches(id, changed string) bool {
	if strings.HasSuffix(id, "/") {
		return strings.HasPrefix(changed, id) || strings.Contains(changed, "/"+id)
	}
	return id == changed || strings.HasSuffix(id, "/"+changed) || strings.HasSuffix(changed, "/"+id)
}
