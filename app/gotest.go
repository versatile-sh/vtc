package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
		fmt.Fprintln(stderr, "vtc: go-test needs the words of a go test command\n(see vtc --help)")
		return ExitUsage
	}
	root := ""
	if dir := vxengine.UserCacheDir(env.Environ); dir != "" {
		root = filepath.Join(dir, "vtc")
	}
	goRoute := func() int {
		cache := ""
		if reuse {
			cache = localTestbin(env.Dir)
			ignoreVxc(env.Dir)
		}
		return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: cache, MaxBytes: testbinMax(env.Environ, stderr), UserCache: vxengine.UserCacheDir(env.Environ)})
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

func testbinMax(environ []string, stderr io.Writer) int64 {
	v, ok := lookupEnv(environ, "VTC_TESTBIN_MAX_SIZE")
	if !ok {
		return gobin.DefaultMaxBytes
	}
	n, err := gobin.ParseSize(v)
	if err != nil {
		fmt.Fprintf(stderr, "vtc: warning: VTC_TESTBIN_MAX_SIZE=%q is not a size such as 512M or 10G; using 10G\n", v)
		return gobin.DefaultMaxBytes
	}
	return n
}

func localTestbin(dir string) string {
	return filepath.Join(dir, ".vxc", "vtc", "testbin")
}

func ignoreVxc(dir string) {
	root := filepath.Join(dir, ".vxc")
	if os.MkdirAll(root, 0o750) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Clean(filepath.Join(root, ".gitignore")), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString("*\n")
	_ = f.Close()
}
