package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/vtc/internal/prebuilt"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

const (
	buildDirName   = "build"
	goTestBuiltCmd = "go-test-built"
)

func goTestBuilt(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "shinsoku: go-test-built needs a build directory and the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	return prebuilt.Run(ctx, prebuilt.RunRequest{Dir: env.Dir, Build: args[0], Args: args[1:], Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr})
}

func buildPlan(ctx context.Context, t ciTarget, plan ci.Plan, planPath string, data []byte, stdout io.Writer) {
	if t.wrapper != nil {
		fmt.Fprintln(stdout, "built    nothing, the shards run vxtest, which builds its own test binaries")
		return
	}
	out := filepath.Join(filepath.Dir(planPath), buildDirName)
	b, err := prebuilt.Build(ctx, prebuilt.BuildRequest{Dir: t.dir, Environ: t.environ, Flags: t.flags, Packages: plan.Listing.Packages, Plan: ci.ID(data), Out: out})
	if err != nil {
		fmt.Fprintf(stdout, "built    nothing, every shard compiles its packages: %v\n", err)
		return
	}
	if b.Note != "" {
		fmt.Fprintf(stdout, "built    warning: %s\n", b.Note)
	}
	fmt.Fprintf(stdout, "built    %s with a test binary, %s without test files, %s left to go test; %s\n",
		plural(b.Binaries, "package"), plural(b.NoTests, "package"), plural(b.Left, "package"), out)
}

func trustedBuild(planPath string, data []byte, flags string, withCover bool, stderr io.Writer) string {
	exe := self()
	dir := filepath.Join(filepath.Dir(planPath), buildDirName)
	if exe == "" || withCover {
		return ""
	}
	if _, err := os.Stat(filepath.Join(dir, prebuilt.ManifestFile)); err != nil {
		return ""
	}
	m, err := prebuilt.Load(dir)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "shinsoku: %s ignored: %v\n", dir, err)
		return ""
	case m.Plan != ci.ID(data) || m.Flags != flags:
		fmt.Fprintf(stderr, "shinsoku: %s ignored: built for another plan or other flags\n", dir)
		return ""
	}
	return dir
}

func builtCommand(command, build string) string {
	rest, ok := strings.CutPrefix(command, "go test ")
	if !ok || build == "" {
		return command
	}
	return ci.Quote(self()) + " " + goTestBuiltCmd + " " + ci.Quote(build) + " " + rest
}
