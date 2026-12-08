package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/gobin"
)

const (
	batchFlag  = "-batch"
	testBinEnv = "SHINSOKU_TESTBIN"
)

type batchJob struct {
	Args []string `json:"args"`
	Out  string   `json:"out"`
}

type batchResult struct {
	Codes   []int `json:"codes"`
	BuildMS int64 `json:"build_ms"`
	RunMS   int64 `json:"run_ms"`
}

type batchSpec struct {
	Jobs  []batchJob `json:"jobs"`
	Codes string     `json:"codes"`
}

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "shinsoku: go-test needs the words of a go test command\n(see shinsoku --help)")
		return ExitUsage
	}
	req := gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: testBinCache(env.Environ), Self: self()}
	if args[0] == batchFlag && len(args) == 2 {
		return goTestBatch(ctx, req, args[1], stderr)
	}
	return gobin.Run(ctx, req)
}

func goKeepCmd(env Env, args []string) int {
	if len(args) < 2 {
		return ExitUsage
	}
	return gobin.Keep(args[0], args[1:], env.Environ)
}

func testBinCache(environ []string) string {
	for _, kv := range slices.Backward(environ) {
		if dir, ok := strings.CutPrefix(kv, testBinEnv+"="); ok && dir != "" {
			return dir
		}
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "shinsoku", "testbin")
}

func goTestBatch(ctx context.Context, req gobin.Request, specPath string, stderr io.Writer) int {
	var spec batchSpec
	data, err := os.ReadFile(filepath.Clean(specPath))
	if err == nil {
		err = json.Unmarshal(data, &spec)
	}
	if err != nil || len(spec.Jobs) == 0 {
		fmt.Fprintf(stderr, "shinsoku: go-test: cannot read the batch %s: %v\n", specPath, err)
		return ExitUsage
	}
	jobs := make([]gobin.Job, len(spec.Jobs))
	for i, j := range spec.Jobs {
		f, err := os.Create(filepath.Clean(j.Out))
		if err != nil {
			fmt.Fprintf(stderr, "shinsoku: go-test: %v\n", err)
			return ExitUsage
		}
		defer f.Close()
		jobs[i] = gobin.Job{Args: j.Args, Stdout: f, Stderr: stderr}
	}
	start := req.Now()
	codes, built := gobin.RunBatch(ctx, req, jobs)
	out, err := json.Marshal(batchResult{Codes: codes, BuildMS: built.Milliseconds(), RunMS: req.Now().Sub(start).Milliseconds()})
	if err == nil {
		err = os.WriteFile(filepath.Clean(spec.Codes), out, 0o600)
	}
	if err != nil {
		fmt.Fprintf(stderr, "shinsoku: go-test: %v\n", err)
		return ExitUsage
	}
	return ExitOK
}
