package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/gobin"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
	"github.com/versatile-sh/shinsoku/vxengine"
)

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	engine := len(args) > 0 && args[0] == gotestsplit.EngineWord
	if engine {
		args = args[1:]
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "shinsoku: go-test needs the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	cache := ""
	if dir, err := os.UserCacheDir(); err == nil {
		cache = filepath.Join(dir, "shinsoku")
	}
	goRoute := func() int {
		return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: subdir(cache, "testbin")})
	}
	if !engine {
		return goRoute()
	}
	return vxengine.Run(ctx, vxengine.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Shared: env.Shared, Stdout: stdout, Stderr: stderr, Cache: subdir(cache, "vxtest")}, goRoute)
}

func subdir(root, name string) string {
	if root == "" {
		return ""
	}
	return filepath.Join(root, name)
}
