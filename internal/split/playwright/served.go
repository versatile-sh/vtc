package playwright

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

var errTestText = errors.New("the test directories are too large to read")

const servedSkip = "the served build is the one the coverage was recorded on"

var compiledExts = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte", ".css", ".scss", ".sass", ".less"}

var builders = []string{"tsc", "webpack", "rollup", "esbuild", "rspack", "parcel", "turbo", "nx", "gulp", "grunt", "make", "swc", "babel", "tsup", "unbuild"}

func (b *BuildState) usable() bool { return b != nil && (b.Same || b.Scripts) }

func (b *BuildState) loaded(loads []string) bool {
	return slices.ContainsFunc(b.Changed, func(p string) bool { return slices.Contains(loads, p) })
}

func (j *judge) leaveOutServed(app []string) (rest []string, skipped []Skip) {
	refusal := j.servedRefusal()
	for _, f := range app {
		rel, ok := j.cov.rel(f)
		if !ok {
			rest = append(rest, f)
			continue
		}
		if why := j.servedKeeps(rel, f, refusal); why != "" {
			j.keep(rel, why)
			rest = append(rest, f)
			continue
		}
		skipped = append(skipped, Skip{File: rel, Reason: servedSkip})
	}
	return rest, skipped
}

func (j *judge) servedKeeps(rel, abs, refusal string) string {
	if refusal != "" {
		return refusal
	}
	if slices.ContainsFunc(j.testDirs, func(d string) bool { return inside(d, rel) }) {
		return "it lies in a test directory, where a spec can read it without the build"
	}
	if buildInput(rel) {
		return "a build input"
	}
	if !compiled(rel) {
		return "it is not code or a style the build compiles, so a spec can read it from disk"
	}
	needles := []string{rel, path.Base(rel)}
	dir := path.Dir(rel)
	if dir != "." {
		needles = append(needles, dir)
	}
	if j.namedByTests(needles, ancestors(dir)) || j.named(needles) {
		return "a test file, or a module an end-to-end run loads, names it or its folder, so a spec may read it from disk"
	}
	rt, _ := j.runtimeOf()
	if slices.Contains(rt.served, rel) {
		return "a script the web server runs"
	}
	info, err := os.Lstat(abs)
	switch {
	case err != nil:
		return "it is gone, and the build cannot say what it was for"
	case info.ModTime().After(j.cov.Build.Oldest):
		return "it changed after the build was written, so the build may not hold the change"
	}
	return ""
}

const (
	ancestorLevels = 3
	maxTestFiles   = 20_000
	maxTestBytes   = 64 << 20
)

func (j *judge) namedByTests(needles, folders []string) bool {
	if !j.testTextOK {
		j.testTextOK = true
		j.testText = j.readTestText()
	}
	return j.testText == "" || mentions(j.testText, needles) || slices.ContainsFunc(folders, func(d string) bool { return namesDir(j.testText, d) })
}

func ancestors(dir string) []string {
	var out []string
	for d := path.Dir(dir); d != "." && d != "/" && strings.Contains(d, "/") && len(out) < ancestorLevels; d = path.Dir(d) {
		out = append(out, d)
	}
	return out
}

func (j *judge) readTestText() string {
	top, err := os.OpenRoot(j.root)
	if err != nil {
		return ""
	}
	defer top.Close()
	var b strings.Builder
	files := 0
	for _, d := range j.testDirs {
		err := filepath.WalkDir(filepath.Join(j.root, filepath.FromSlash(d)), func(p string, e fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case e.IsDir() && e.Name() == "node_modules":
				return filepath.SkipDir
			case e.Type()&fs.ModeSymlink != 0:
				return errTestText
			case !e.Type().IsRegular():
				return nil
			}
			info, err := e.Info()
			if err != nil || info.Size() > 4<<20 {
				return errTestText
			}
			if files++; files > maxTestFiles || b.Len()+int(info.Size()) > maxTestBytes {
				return errTestText
			}
			rel, err := filepath.Rel(j.root, p)
			if err != nil {
				return err
			}
			data, err := top.ReadFile(rel)
			if err != nil {
				return err
			}
			b.Write(data)
			b.WriteByte('\n')
			return nil
		})
		if err != nil {
			return ""
		}
	}
	return b.String()
}

func compiled(rel string) bool {
	return slices.Contains(compiledExts, strings.ToLower(path.Ext(rel)))
}

func (j *judge) servedRefusal() string {
	if !j.server.known {
		return "the web server is not known, so the build may not be what the tests use"
	}
	rt, ok := j.runtimeOf()
	switch {
	case !ok:
		return "the web server's scripts could not be followed"
	case rt.opaque || rt.servedOpaque:
		return "a module the web server runs computes an import"
	case !rt.exact:
		return "a script of the web server could not be followed"
	case mayBuild(rt.scripts):
		return "the web server's command may build the application, so the build read now may not be the one the tests use"
	}
	return ""
}

func mayBuild(texts []string) bool {
	for _, text := range texts {
		words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return !(r == '-' || r == ':' || r == '_' || r == '.' || unicode.IsLetter(r) || unicode.IsDigit(r))
		})
		for _, w := range words {
			for _, p := range []string{"build", "prebuild", "prepare", "compile", "bundle"} {
				if strings.HasPrefix(w, p) {
					return true
				}
			}
			if strings.HasSuffix(w, ":build") || slices.Contains(builders, w) {
				return true
			}
		}
	}
	return false
}
