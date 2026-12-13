package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/gobin"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	engine, reuse := false, true
	if len(args) > 0 && args[0] == gotestsplit.EngineWord {
		engine, reuse, args = true, false, args[1:]
		if len(args) > 0 && args[0] == gotestsplit.ReuseWord {
			reuse, args = true, args[1:]
		}
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "shinsoku: go-test needs the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	args = expArgs(env.Environ, args)
	root := ""
	if dir := userCacheDir(env.Environ); dir != "" {
		root = filepath.Join(dir, "shinsoku")
	}
	goRoute := func() int {
		cache := ""
		if reuse {
			cache = subdir(root, "testbin")
		}
		return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: cache})
	}
	if !engine {
		return goRoute()
	}
	r := vxengine.Request{Binary: vxengine.Find(env.Environ), InProcess: vxengine.InProcessAllowed(env.Environ), Dir: env.Dir, Args: args, Environ: env.Environ, Stdout: stdout, Stderr: stderr, Groups: env.Groups,
		Cache: subdir(root, "vxtest")}
	return vxengine.Run(ctx, r, goRoute)
}

func subdir(root, name string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, name)
}

func userCacheDir(environ []string) string {
	get := func(key string) string {
		for _, kv := range slices.Backward(environ) {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	}
	if dir := get("XDG_CACHE_HOME"); filepath.IsAbs(dir) {
		return dir
	}
	if home := get("HOME"); filepath.IsAbs(home) && runtime.GOOS == "linux" {
		return filepath.Join(home, ".cache")
	}
	dir, _ := os.UserCacheDir()
	return dir
}
