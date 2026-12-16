package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/versatile-sh/vtc/internal/gobin"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

func goTestCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	engine, o := false, engineOptions{reuse: true}
	if len(args) > 0 && args[0] == gotestsplit.EngineWord {
		engine = true
		o, args = engineWords(args[1:])
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "vtc: go-test needs the words of a go test command\n(see vtc --help)")
		return ExitUsage
	}
	root := ""
	if dir := vxengine.UserCacheDir(env.Environ); dir != "" {
		root = filepath.Join(dir, "vtc")
	}
	built := o.builtMark()
	defer built()
	goRoute := func() int {
		built()
		cache := ""
		if o.reuse {
			cache = localTestbin(env.Dir)
			ignoreVxc(env.Dir)
		}
		return gobin.Run(ctx, gobin.Request{Dir: env.Dir, Args: args, Environ: env.Environ, Now: env.Now, Stdout: stdout, Stderr: stderr, Cache: cache, MaxBytes: testbinMax(env.Environ, stderr), UserCache: vxengine.UserCacheDir(env.Environ)})
	}
	if !engine {
		return goRoute()
	}
	r := vxengine.Request{Binary: vxengine.Find(env.Environ), InProcess: vxengine.InProcessAllowed(env.Environ), Dir: env.Dir, Args: args, Environ: env.Environ, Stdout: stdout, Stderr: stderr, Groups: env.Groups,
		Cache: subdir(root, "vxtest"), State: o.state, Overlap: o.overlap, Debug: o.debug || debugFromEnv(env.Environ), Cut: o.cut, CutReport: o.cutReport(env.Environ), Started: built}
	return vxengine.Run(ctx, r, goRoute)
}

type engineOptions struct {
	reuse   bool
	overlap bool
	debug   bool
	cut     bool
	state   string
	built   string
}

// cutReport is where the engine says what it cut: beside the results, where the splitter looks for it.
func (o engineOptions) cutReport(environ []string) string {
	results, _ := lookupEnv(environ, resultsVar)
	if !o.cut || !filepath.IsAbs(results) {
		return ""
	}
	return results + gotestsplit.WaySuffix
}

// builtMark returns what makes the file of BuiltWord, once, whoever asks and however often.
func (o engineOptions) builtMark() func() {
	return sync.OnceFunc(func() {
		if o.built != "" {
			_ = os.WriteFile(o.built, nil, 0o600)
		}
	})
}

// engineWords takes vtc's own words, which follow EngineWord in any order, off the words of the go test command.
func engineWords(args []string) (engineOptions, []string) {
	var o engineOptions
	for ; len(args) > 0; args = args[1:] {
		state, told := strings.CutPrefix(args[0], gotestsplit.StateWord)
		built, marks := strings.CutPrefix(args[0], gotestsplit.BuiltWord)
		switch {
		case told:
			o.state = state
		case marks:
			o.built = built
		case args[0] == gotestsplit.ReuseWord:
			o.reuse = true
		case args[0] == gotestsplit.OverlapWord:
			o.overlap = true
		case args[0] == gotestsplit.DebugWord:
			o.debug = true
		case args[0] == gotestsplit.CutWord:
			o.cut = true
		default:
			return o, args
		}
	}
	return o, args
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

func debugFromEnv(environ []string) bool {
	v, _ := lookupEnv(environ, debugVar)
	return v == "1"
}
