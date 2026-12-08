// Package vxengine runs the words of a go test command through the vxtest engine, in process, when every word and the
// environment allow it; anything else, and a vxtest setup failure, runs the fallback, so the result stays go test's.
package vxengine

import (
	"bytes"
	"context"
	"io"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/versatile-sh/vxc/test/app"
)

// Request is one go test invocation and the absolute directory of the engine's caches; Shared says Environ is this
// process's own environment, the only one vxtest reads.
type Request struct {
	Dir     string
	Args    []string
	Environ []string
	Shared  bool
	Stdout  io.Writer
	Stderr  io.Writer
	Cache   string
}

var bareFlags = []string{"json", "short", "race"}

var valueFlags = []string{"count", "p", "timeout", "run", "skip", "parallel", "cpu", "shuffle", "tags", "vet"}

// Run runs r through vxtest and returns its exit code; fallback runs instead when vxtest cannot run r as go test would.
func Run(ctx context.Context, r Request, fallback func() int) int {
	args, ok := Args(r)
	if !ok {
		return fallback()
	}
	out := &watched{w: r.Stdout}
	var errs bytes.Buffer
	code := app.Test(ctx, r.Dir, args, out, &errs)
	if code == 2 && !out.wrote {
		return fallback()
	}
	_, _ = r.Stderr.Write(errs.Bytes())
	return code
}

type watched struct {
	w     io.Writer
	wrote bool
}

func (w *watched) Write(b []byte) (int, error) {
	w.wrote = w.wrote || len(b) > 0
	return w.w.Write(b)
}

// Args returns the vxtest command line of r, or false when a word, the environment or the cache keeps r off vxtest.
func Args(r Request) ([]string, bool) {
	if runtime.GOOS == "windows" || r.Cache == "" || !r.Shared || lookup(r.Environ, "GOFLAGS") != "" {
		return nil, false
	}
	flags, pkgs, ok := split(r.Args)
	if !ok {
		return nil, false
	}
	own := []string{"-all", "-no-config", "-remote=", "-cache", r.Cache}
	return slices.Concat(own, pkgs, []string{"--"}, flags), true
}

func split(words []string) ([]string, []string, bool) {
	json := false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			pkgs := words[i:]
			if !json || slices.ContainsFunc(pkgs, func(p string) bool { return strings.HasPrefix(p, "-") }) {
				return nil, nil, false
			}
			return words[:i], pkgs, true
		}
		name, value, has := strings.Cut(strings.TrimLeft(w, "-"), "=")
		switch {
		case slices.Contains(bareFlags, name):
			if has {
				return nil, nil, false
			}
			json = json || name == "json"
		case slices.Contains(valueFlags, name):
			if !has {
				if i+1 >= len(words) {
					return nil, nil, false
				}
				i++
				value = words[i]
			}
			if !valid(name, value) {
				return nil, nil, false
			}
		default:
			return nil, nil, false
		}
	}
	return nil, nil, false
}

func valid(name, value string) bool {
	switch name {
	case "count":
		return value == "1"
	case "p":
		n, err := strconv.Atoi(value)
		return err == nil && n > 0
	}
	return true
}

func lookup(environ []string, key string) string {
	v := ""
	for _, kv := range environ {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}
