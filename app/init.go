package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/core/plan"
	"github.com/versatile-sh/vtc/port"
)

func initCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("init")
	fs := flagSet(c)
	from := fs.String("from", "", "")
	force := fs.Bool("force", false, "")
	expand := fs.String("expand", "", "")
	independent := fs.String("independent", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("init takes no arguments (see vtc init --help)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	f := env.Registry.Formats[0]
	if exists(filepath.Join(env.Dir, runnerConfig)) {
		return badUsage(runnerConfigMessage)
	}
	path := filepath.Join(env.Dir, f.File())
	if exists(path) && !*force {
		return fmt.Errorf("%s already exists (fix: vtc init --force to overwrite it)", path)
	}
	data, summary, err := initContent(ctx, env, f, *from, port.SourceOptions{Expand: splitList(*expand), Independent: splitList(*independent)}, stderr)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Fprintf(stdout, "wrote %s: %s\n", f.File(), summary)
	if err := ignoreStateDir(env.Dir); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "next: vtc plan, then vtc run --serial --label reference, then vtc run, then vtc compare")
	return nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func initContent(ctx context.Context, env Env, f port.ConfigFormat, from string, opts port.SourceOptions, stderr io.Writer) ([]byte, string, error) {
	if from != "" {
		source, arg, err := env.Registry.source(from)
		if err != nil {
			return nil, "", err
		}
		return fromSource(ctx, env, f, source, arg, from, opts)
	}
	if detected := detect(env.Dir); detected != "" {
		source, arg, err := env.Registry.source(detected)
		if err == nil {
			data, summary, err := fromSource(ctx, env, f, source, arg, detected, opts)
			if err == nil {
				return data, summary, nil
			}
			fmt.Fprintf(stderr, "vtc: %s: %v; writing a starter file instead\n", detected, err)
		}
	}
	return f.Starter(), "a starter file; replace its commands with yours", nil
}

func fromSource(ctx context.Context, env Env, f port.ConfigFormat, source port.StepSource, arg, spec string, opts port.SourceOptions) ([]byte, string, error) {
	g, err := source.Gate(ctx, env.Dir, arg, opts)
	if errors.Is(err, port.ErrNotFound) {
		return nil, "", coded(codeUnknownTarget, err)
	}
	if err != nil {
		return nil, "", err
	}
	if err := plan.Validate(g); err != nil {
		return nil, "", fmt.Errorf("%s produced an invalid gate: %w", spec, err)
	}
	data, err := f.Encode(port.Config{Gates: []port.Gate{g}})
	if err != nil {
		return nil, "", err
	}
	summary := fmt.Sprintf("gate %s, %d steps from %s", g.Name, len(g.Steps), spec)
	if chains := chained(g); len(chains) > 0 {
		summary += fmt.Sprintf("\nchained in file order, as mise runs them: %s\nto let the commands of a task run in parallel: vtc init --from %s --independent <task>|all --force", strings.Join(chains, ", "), spec)
	}
	return data, summary, nil
}

func detect(dir string) string {
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return "mise:" + defaultGate
		}
	}
	return ""
}

// ignoreStateDir makes .vtc with the folders every run fills, so its time stays the same from the first test on: a test that
// lists the project folder is keyed by it.
func ignoreStateDir(dir string) error {
	for _, name := range []string{"runs", "times", "passed"} {
		if err := os.MkdirAll(filepath.Join(dir, stateDir, name), 0o755); err != nil {
			return err
		}
	}
	path := filepath.Join(dir, stateDir, ".gitignore")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte("*\n"), 0o644)
}

func chained(g port.Gate) []string {
	var chains, cur []string
	flush := func() {
		if len(cur) > 0 {
			chains = append(chains, strings.Join(cur, " -> "))
		}
		cur = nil
	}
	for i, s := range g.Steps {
		if i == 0 || !slices.Contains(s.Needs, g.Steps[i-1].ID) {
			flush()
			continue
		}
		if len(cur) == 0 {
			cur = []string{g.Steps[i-1].ID}
		}
		cur = append(cur, s.ID)
	}
	flush()
	return chains
}
