package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func goEnvKey(env Env, extra map[string]string) (string, bool) {
	vars := map[string]string{}
	for _, kv := range env.Environ {
		k, v, _ := strings.Cut(kv, "=")
		vars[k] = v
	}
	for k, v := range extra {
		vars[k] = v
	}
	names := make([]string, 0, len(vars))
	for k := range vars {
		if goEnvRelevant(k) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	sum := sha256.New()
	fmt.Fprintf(sum, "dir %q\n", env.Dir)
	for _, k := range names {
		fmt.Fprintf(sum, "env %q %q\n", k, vars[k])
	}
	path := vars["PATH"]
	goBin, goroot, ok := realToolchain(lookIn(path, "go", env.Dir), vars["GOROOT"])
	if !ok {
		return "", false
	}
	fmt.Fprintf(sum, "go %s\n", statLine(goBin))
	fmt.Fprintf(sum, "version %s\n", contentLine(filepath.Join(goroot, "VERSION")))
	cc := vars["CC"]
	if cc == "" {
		cc = "gcc"
	}
	fmt.Fprintf(sum, "cc %s\n", statLine(lookIn(path, strings.Fields(cc + " ")[0], env.Dir)))
	fmt.Fprintf(sum, "goenv %s\n", contentLine(filepath.Join(goroot, "go.env")))
	fmt.Fprintf(sum, "config %s\n", contentLine(userGoEnv(vars)))
	for dir := env.Dir; dir != ""; {
		for _, name := range []string{"go.mod", "go.work"} {
			fmt.Fprintf(sum, "up %s\n", contentLine(filepath.Join(dir, name)))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return hex.EncodeToString(sum.Sum(nil)), true
}

func realToolchain(goBin, goroot string) (string, string, bool) {
	if goBin == "" {
		return "", "", false
	}
	real, err := filepath.EvalSymlinks(goBin)
	if err != nil {
		return "", "", false
	}
	if base := filepath.Base(real); base != "go" && base != "go.exe" {
		return "", "", false
	}
	bin := filepath.Dir(real)
	root := filepath.Dir(bin)
	if filepath.Base(bin) != "bin" {
		return "", "", false
	}
	if fi, err := os.Stat(filepath.Join(root, "VERSION")); err != nil || !fi.Mode().IsRegular() {
		return "", "", false
	}
	if !isDir(filepath.Join(root, "src", "runtime")) || !isDir(filepath.Join(root, "pkg", "tool")) || !nativeBinary(real) {
		return "", "", false
	}
	if goroot != "" {
		set, err := filepath.EvalSymlinks(goroot)
		if err != nil || set != root {
			return "", "", false
		}
	}
	return real, root, true
}

func nativeBinary(path string) bool {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 2)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return string(head) != "#!"
}

func contentLine(path string) string {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return path + " absent"
	}
	sum := sha256.Sum256(data)
	return path + " " + hex.EncodeToString(sum[:])
}

func goFor(env Env, extra map[string]string) string {
	path := environValue(env.Environ, "PATH")
	if p, ok := extra["PATH"]; ok {
		path = p
	}
	if bin := lookIn(path, "go", env.Dir); bin != "" {
		return bin
	}
	return "go"
}

func goEnvRelevant(k string) bool {
	switch k {
	case "PATH", "CC", "CXX", "AR", "PKG_CONFIG", "FC", "GCCGO", "HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "AppData", "LocalAppData",
		"USERPROFILE":
		return true
	}
	return strings.HasPrefix(k, "GO") || strings.HasPrefix(k, "CGO")
}

func userGoEnv(vars map[string]string) string {
	if p := vars["GOENV"]; p != "" {
		return p
	}
	var base string
	switch runtime.GOOS {
	case "windows":
		base = vars["AppData"]
	case "darwin":
		if home := vars["HOME"]; home != "" {
			base = filepath.Join(home, "Library", "Application Support")
		}
	default:
		if base = vars["XDG_CONFIG_HOME"]; base == "" && vars["HOME"] != "" {
			base = filepath.Join(vars["HOME"], ".config")
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "go", "env")
}

func lookIn(path, name, dir string) string {
	if strings.ContainsRune(name, filepath.Separator) {
		return name
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			d = "."
		}
		if !filepath.IsAbs(d) {
			d = filepath.Join(dir, d)
		}
		for _, n := range exeNames(name) {
			p := filepath.Join(d, n)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	return ""
}

func exeNames(name string) []string {
	if runtime.GOOS == "windows" {
		return []string{name + ".exe", name}
	}
	return []string{name}
}

func statLine(path string) string {
	if path == "" {
		return "none"
	}
	fi, err := os.Stat(path)
	if err != nil {
		return path + " absent"
	}
	return fmt.Sprintf("%s %d %d", path, fi.Size(), fi.ModTime().UnixNano())
}

func goEnvFile(env Env, key string) string {
	return filepath.Join(env.cache(), "shinsoku", "goenv", key+".json")
}

func readGoEnvCache(env Env, key string) ([]byte, bool) {
	data, err := os.ReadFile(goEnvFile(env, key))
	return data, err == nil && len(data) > 0
}

func writeGoEnvCache(env Env, key string, out []byte) {
	file := goEnvFile(env, key)
	if os.MkdirAll(filepath.Dir(file), 0o750) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "tmp-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(out)
	if tmp.Close() != nil || werr != nil || os.Rename(tmp.Name(), file) != nil {
		os.Remove(tmp.Name())
	}
}
