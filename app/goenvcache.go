package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// goEnvKey names the stored answer of go env -json: it changes with the go binary, every environment value the go
// command reads, the config files it merges and the go.mod and go.work files above the directory.
func goEnvKey(env Env, extra map[string]string) string {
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
	goBin := lookIn(path, "go", env.Dir)
	fmt.Fprintf(sum, "go %s\n", statLine(goBin))
	cc := vars["CC"]
	if cc == "" {
		cc = "gcc"
	}
	fmt.Fprintf(sum, "cc %s\n", statLine(lookIn(path, strings.Fields(cc + " ")[0], env.Dir)))
	goroot := vars["GOROOT"]
	if goroot == "" && goBin != "" {
		goroot = filepath.Dir(filepath.Dir(goBin))
	}
	fmt.Fprintf(sum, "goenv %s\n", statLine(filepath.Join(goroot, "go.env")))
	fmt.Fprintf(sum, "config %s\n", statLine(userGoEnv(vars)))
	for dir := env.Dir; dir != ""; {
		for _, name := range []string{"go.mod", "go.work"} {
			fmt.Fprintf(sum, "up %s\n", statLine(filepath.Join(dir, name)))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func goEnvRelevant(k string) bool {
	switch k {
	case "PATH", "CC", "CXX", "HOME", "XDG_CONFIG_HOME", "AppData", "USERPROFILE":
		return true
	}
	return strings.HasPrefix(k, "GO") || strings.HasPrefix(k, "CGO")
}

func userGoEnv(vars map[string]string) string {
	if p := vars["GOENV"]; p != "" {
		return p
	}
	base := vars["XDG_CONFIG_HOME"]
	if base == "" {
		if home := vars["HOME"]; home != "" {
			base = filepath.Join(home, ".config")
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
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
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
