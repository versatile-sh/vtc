package vxengine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func cold(environ []string, p parsed) bool {
	if ci := lookup(environ, "CI"); ci == "" || ci == "false" || ci == "0" {
		return false
	}
	mark := warmMark(environ, p)
	if mark == "" {
		return false
	}
	return !exists(mark) || !exists(compiled(mark))
}

func noteWarm(environ []string, p parsed) {
	mark := warmMark(environ, p)
	if mark == "" || exists(mark) || !exists(compiled(mark)) {
		return
	}
	if os.MkdirAll(filepath.Dir(mark), 0o750) == nil {
		_ = os.WriteFile(mark, nil, 0o600)
	}
}

func compiled(mark string) string { return filepath.Join(filepath.Dir(filepath.Dir(mark)), "obj") }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func warmMark(environ []string, p parsed) string {
	dir := lookup(environ, "GOCACHE")
	if dir == "" {
		if dir = UserCacheDir(environ); dir != "" {
			dir = filepath.Join(dir, "go-build")
		}
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	h := sha256.New()
	for i, f := range p.flags {
		name, value, has := strings.Cut(strings.TrimLeft(f, "-"), "=")
		switch {
		case name == "race" && strings.HasPrefix(f, "-"):
			fmt.Fprint(h, "race\x00")
		case name == "tags" && strings.HasPrefix(f, "-"):
			if !has && i+1 < len(p.flags) {
				value = p.flags[i+1]
			}
			fmt.Fprintf(h, "tags %s\x00", value)
		}
	}
	for _, name := range []string{"GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT", "GOTOOLCHAIN"} {
		fmt.Fprintf(h, "%s %s\x00", name, lookup(environ, name))
	}
	return filepath.Join(dir, "vxtest", "warm", hex.EncodeToString(h.Sum(nil)[:8]))
}
