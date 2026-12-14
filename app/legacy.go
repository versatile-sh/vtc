package app

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	legacyConfigFile = "shinsoku.yml"
	legacyStateDir   = ".shinsoku"
	legacyEnvPrefix  = "SHINSOKU_"
	envPrefix        = "VTC_"
)

// LegacyEnviron maps every SHINSOKU_* variable that has no VTC_* twin to its VTC_* name and returns the warnings to print, one per variable.
func LegacyEnviron(environ []string) ([]string, []string) {
	set := make(map[string]bool, len(environ))
	for _, kv := range environ {
		if name, _, ok := strings.Cut(kv, "="); ok {
			set[name] = true
		}
	}
	out := environ
	var warnings []string
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, "=")
		rest, legacy := strings.CutPrefix(name, legacyEnvPrefix)
		if !ok || !legacy || rest == "" {
			continue
		}
		current := envPrefix + rest
		if set[current] {
			continue
		}
		out = append(out[:len(out):len(out)], current+"="+value)
		warnings = append(warnings, fmt.Sprintf("%s is deprecated: use %s", name, current))
	}
	return out, warnings
}

func (env Env) warn(format string, args ...any) {
	if env.Warn != nil {
		fmt.Fprintf(env.Warn, "vtc: warning: "+format+"\n", args...)
	}
}

func (env Env) legacyConfig(name string) (string, bool) {
	_, current := os.Stat(filepath.Join(env.Dir, name))
	_, legacy := os.Stat(filepath.Join(env.Dir, legacyConfigFile))
	if current == nil {
		if legacy == nil {
			env.warn("%s is ignored because %s exists: delete it", legacyConfigFile, name)
		}
		return name, false
	}
	if legacy != nil {
		return name, false
	}
	env.warn("%s is deprecated: rename it to %s", legacyConfigFile, name)
	return legacyConfigFile, true
}

func (env Env) migrateState() {
	old := filepath.Join(env.Dir, legacyStateDir)
	current := filepath.Join(env.Dir, stateDir)
	if _, err := os.Stat(current); err == nil {
		return
	}
	if info, err := os.Stat(old); err != nil || !info.IsDir() {
		return
	}
	tmp, err := os.MkdirTemp(env.Dir, legacyStateDir+"-copy-")
	if err != nil {
		return
	}
	if err := copyTree(old, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return
	}
	if err := os.Rename(tmp, current); err != nil {
		_ = os.RemoveAll(tmp)
		return
	}
	env.warn("%s is deprecated: its contents were copied to %s", legacyStateDir, stateDir)
}

func copyTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o750)
		case d.Type().IsRegular():
			return copyFile(path, target)
		}
		return nil
	})
}

func copyFile(from, to string) error {
	in, err := os.Open(filepath.Clean(from))
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Clean(to), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
