package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/core/graph"
	"github.com/versatile-sh/shinsoku/golist"
	"github.com/versatile-sh/shinsoku/port"
	graphreport "github.com/versatile-sh/shinsoku/report/graph"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

var graphCommand = command{
	name: "graph", args: "[task...]",
	summary: "Print the task graph: tasks, what each needs, the locks they share, and with --packages the Go packages.",
	about: "The graph is printed as Graphviz DOT, Mermaid or JSON. Name tasks to print only them and the tasks they need.\n" +
		"shinsoku run --graph prints the same graph for the tasks a run would select.",
	options: []option{
		{[]string{"packages"}, "", "add the Go packages each task covers and the imports between them"},
		{[]string{"format"}, "<dot|mermaid|json>", "the output format (default dot)"},
		gateOption,
		cwdOption,
	},
}

type graphValue struct {
	on   *bool
	file *string
}

func (g graphValue) String() string {
	if g.file == nil {
		return ""
	}
	return *g.file
}

func (g graphValue) Set(v string) error {
	switch v {
	case "true":
		*g.on, *g.file = true, ""
	case "false":
		*g.on, *g.file = false, ""
	default:
		*g.on, *g.file = true, v
	}
	return nil
}

func (graphValue) IsBoolFlag() bool { return true }

func graphCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := flagSet(graphCommand)
	withPackages := fs.Bool("packages", false, "")
	format := fs.String("format", graphreport.FormatDOT, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	tasks, err := parseArgs(graphCommand, fs, args)
	if err != nil {
		return err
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
	if g, err = scope(g, cfg, runOptions{tasks: tasks}); err != nil {
		return err
	}
	return printGraph(ctx, env, g, *withPackages, *format, stdout)
}

func printGraph(ctx context.Context, env Env, g port.Gate, withPackages bool, format string, w io.Writer) error {
	built, err := buildGraph(ctx, env, g, withPackages)
	if err != nil {
		return err
	}
	if err := graphreport.Write(w, built, format); err != nil {
		return badUsage(err.Error())
	}
	return nil
}

func buildGraph(ctx context.Context, env Env, g port.Gate, withPackages bool) (graph.Graph, error) {
	if !withPackages {
		return graph.Build(g, nil)
	}
	level := &graph.GoLevel{Covers: map[string][]string{}}
	var all []string
	for _, s := range g.Steps {
		l, ok := env.lister(s)
		if !ok {
			continue
		}
		pkgs, err := l.Packages(ctx, s, env.Dir, nil)
		if err != nil {
			return graph.Graph{}, fmt.Errorf("task %s: %w", s.ID, err)
		}
		level.Covers[s.ID] = pkgs
		all = append(all, pkgs...)
	}
	if len(all) > 0 {
		var err error
		if _, level.Imports, err = golist.Imports(ctx, gotestsplit.CLI{Environ: env.Environ}, env.Dir, slices.Compact(slices.Sorted(slices.Values(all)))); err != nil {
			return graph.Graph{}, err
		}
	}
	return graph.Build(g, level)
}

func graphRun(ctx context.Context, env Env, g port.Gate, target string, stdout io.Writer) error {
	if target == "" {
		return printGraph(ctx, env, g, false, graphreport.FormatDOT, stdout)
	}
	if strings.EqualFold(filepath.Ext(target), ".html") {
		return badUsage(fmt.Sprintf("--graph=%s: html is not supported (fix: end the file in .dot, .mmd or .json)", target))
	}
	format, err := graphreport.FormatOf(target)
	if err != nil {
		return badUsage(err.Error())
	}
	path := target
	if !filepath.IsAbs(path) {
		path = filepath.Join(env.Dir, path)
	}
	var buf bytes.Buffer
	if err := printGraph(ctx, env, g, false, format, &buf); err != nil {
		return err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "graph of %s written to %s\n", plural(len(g.Steps), "task"), target)
	return err
}
