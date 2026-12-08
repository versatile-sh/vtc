package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/gobin"
)

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "shinsoku: go-test needs the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	cache := ""
	if dir, err := os.UserCacheDir(); err == nil {
		cache = filepath.Join(dir, "shinsoku", "testbin")
	}
	return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: cache})
}
