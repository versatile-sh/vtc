package app

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/prune"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

var pruneCommand = command{
	name: "prune", args: "<package pattern...>",
	summary: "Write a copy of the repository with only what the named Go packages need to build and test.",
	about: "The copy holds the packages, everything they import from the repository, their tests, embedded and test data,\n" +
		"the module files, the configuration and the files the inputs of the gate select. With --docker, out holds\n" +
		"deps/ (the module files alone, for a cached download layer) and full/ (the whole pruned tree).",
	options: []option{
		{[]string{"docker"}, "", "write deps/ and full/ under the out directory instead of one tree"},
		{[]string{"out-dir"}, "<dir>", "where to write; it must be empty or not exist (default out)"},
		gateOption,
		cwdOption,
	},
}

func pruneCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := flagSet(pruneCommand)
	docker := fs.Bool("docker", false, "")
	out := fs.String("out-dir", "out", "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	patterns, err := parseArgs(pruneCommand, fs, args)
	if err != nil {
		return err
	}
	if len(patterns) == 0 {
		return badUsage("prune needs at least one Go package pattern, for example ./cmd/server (see shinsoku prune --help)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, *name)
	if err != nil {
		return err
	}
	dir := *out
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Dir, dir)
	}
	opts := prune.Options{
		Root: env.Dir, Out: filepath.Clean(dir), ConfigFiles: formatFiles(env), Skip: []string{".git", stateDir}, Docker: *docker,
		Tasks: []prune.Task{{ID: "prune", Dir: ".", Packages: patterns, Test: true}},
	}
	match, hasInputs, err := inputMatcher(g)
	if err != nil {
		return err
	}
	if hasInputs {
		opts.Inputs = match
	}
	if ig, ok := env.Registry.Repo.(interface {
		Ignored(ctx context.Context, dir string, paths []string) ([]string, error)
	}); ok {
		opts.Ignored = func(rels []string) ([]string, error) { return ig.Ignored(ctx, env.Dir, rels) }
	}
	res, err := prune.Prune(ctx, gotestsplit.CLI{Environ: env.Environ}, opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "pruned %s of %s into %s\n", plural(len(res.Files), "file"), plural(len(res.Packages), "package"), *out)
	if *docker {
		fmt.Fprintf(stdout, "%s/%s holds %s, %s/%s the whole tree\n", *out, prune.DepsDir, plural(len(res.Deps), "module file"), *out, prune.FullDir)
	}
	return nil
}

func inputMatcher(g port.Gate) (func(string) bool, bool, error) {
	var globs []string
	for _, s := range g.Steps {
		globs = append(globs, s.Inputs...)
	}
	if len(globs) == 0 {
		return nil, false, nil
	}
	p, err := affect.Compile(globs)
	if err != nil {
		return nil, false, err
	}
	return func(rel string) bool {
		ok, _ := p.Match(rel)
		return ok
	}, true, nil
}
