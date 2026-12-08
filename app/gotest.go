package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/gobin"
)

const testBinEnv = "SHINSOKU_TESTBIN"

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "shinsoku: go-test needs the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Stdout: stdout, Stderr: stderr, Cache: testBinCache(env.Environ), Now: env.Now})
}

func testBinCache(environ []string) string {
	for _, kv := range slices.Backward(environ) {
		if dir, ok := strings.CutPrefix(kv, testBinEnv+"="); ok && dir != "" {
			if abs, err := filepath.Abs(dir); err == nil {
				return abs
			}
			return ""
		}
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "shinsoku", "testbin")
}
