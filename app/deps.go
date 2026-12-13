package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/depwarm"
	"github.com/versatile-sh/vtc/internal/golist"
	"github.com/versatile-sh/vtc/port"
)

const depsPackage = "vtcdepwarm"

var depsCommand = command{
	name: "deps", args: "warm [package...]", example: "shinsoku deps warm --race ./...",
	summary: "Compile the dependencies of the tests into the go build cache, as the test run will.",
	about: "deps warm lists the test closure of the packages (default ./...) with go list -deps -test, keeps the\n" +
		"packages outside the main module, workspace modules and directory replacements, and compiles them with\n" +
		"go test -c of a throwaway package that imports them, so the compile and vet entries are the ones go test\n" +
		"looks up. The module's own packages are left out. Give the build flags of the test run: a flag that\n" +
		"changes the build and is missing here makes every dependency compile again in the run.",
	options: []option{
		{[]string{"race"}, "", "compile with -race"},
		{[]string{"cover"}, "", "compile as go test -cover does"},
		{[]string{"covermode"}, "<mode>", "the -covermode of the test run"},
		{[]string{"tags"}, "<list>", "the -tags of the test run"},
		{[]string{"flags"}, "<go test flags>", "the go test flags of the test run, as one word; only the ones that change the build are used"},
		cwdOption,
	},
}

func depsCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] != "warm" {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
			return helpError{depsCommand}
		}
		return badUsage("deps takes warm: shinsoku deps warm [--race] [--cover] [--tags <list>] [package...]")
	}
	c := depsCommand
	fs := flagSet(c)
	race := fs.Bool("race", false, "")
	cover := fs.Bool("cover", false, "")
	covermode := fs.String("covermode", "", "")
	tags := fs.String("tags", "", "")
	extra := fs.String("flags", "", "")
	cwd := fs.String("cwd", "", "")
	patterns, err := parseArgs(c, fs, args[1:])
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	words := strings.Fields(*extra)
	if *race {
		words = append(words, "-race")
	}
	if *cover {
		words = append(words, "-cover")
	}
	if *covermode != "" {
		words = append(words, "-covermode="+*covermode)
	}
	if *tags != "" {
		words = append(words, "-tags="+*tags)
	}
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	return warmDeps(ctx, env, depwarm.BuildFlags(words), patterns, stdout)
}

func warmDeps(ctx context.Context, env Env, flags, patterns []string, stdout io.Writer) error {
	start := env.Now()
	runner := env.goRunner(port.Step{})
	vals, err := golist.Env(ctx, runner, env.Dir, "GOMOD")
	if err != nil {
		return err
	}
	if vals[0] == "" || vals[0] == os.DevNull {
		return badUsage("deps warm needs a Go module: no go.mod above " + env.Dir)
	}
	pkgs, err := golist.List(ctx, runner, env.Dir, append(append([]string{"-deps", "-test"}, depwarm.ListFlags(flags)...), patterns...)...)
	if err != nil {
		return err
	}
	imports := depwarm.Imports(pkgs)
	dir, err := os.MkdirTemp(filepath.Dir(vals[0]), "_"+depsPackage)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	files := map[string]string{"deps.go": depwarm.Source(depsPackage, imports), "deps_test.go": "package " + depsPackage + "\n"}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return err
		}
	}
	work, err := os.MkdirTemp(env.temp(), "shinsoku-deps-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	args := append([]string{"test", "-c", "-o", filepath.Join(work, "deps.test"), "-debug-actiongraph=" + filepath.Join(work, "graph.json")}, flags...)
	if _, err := runner.Run(ctx, filepath.Dir(dir), "go", append(args, "./"+filepath.Base(dir))...); err != nil {
		return err
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := root.ReadFile("graph.json")
	if err != nil {
		return err
	}
	local := func(p string) bool { return strings.HasSuffix(p, "/"+filepath.Base(dir)) }
	counts, err := depwarm.Count(data, func(p string) bool { return depwarm.Dependency(p, local) })
	if err != nil {
		return err
	}
	flavor := strings.Join(flags, " ")
	if flavor == "" {
		flavor = "no build flags"
	}
	fmt.Fprintf(stdout, "deps     %d packages for %s (%d imported directly): %d compiled, %d cached, %d vetted in %s\n",
		counts.Built, flavor, len(imports), len(counts.Compiled), counts.Built-len(counts.Compiled), len(counts.Vetted),
		env.Now().Sub(start).Round(100*time.Millisecond))
	return nil
}
