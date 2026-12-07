package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/gate-engine/core/plan"
	"github.com/versatile-sh/gate-engine/gatefile"
	"github.com/versatile-sh/gate-engine/port"
)

const ignoreEntry = ".gate/"

func initCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("init", stderr)
	from := fs.String("from", "", "read the steps from a task runner: <source>:<arg>, for example mise:check")
	force := fs.Bool("force", false, "overwrite an existing gate.yml")
	positional, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("init takes no arguments: gate init [--from mise:<task>] [--force]")
	}
	path := filepath.Join(env.Dir, gatefile.Name)
	if _, err := os.Stat(path); err == nil && !*force {
		return fmt.Errorf("%s already exists (fix: gate init --force to overwrite it)", path)
	}
	data, summary, err := initContent(ctx, env, *from, stderr)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Fprintf(stdout, "wrote %s: %s\n", gatefile.Name, summary)
	if env.Registry.Repo.IsRepo(ctx, env.Dir) {
		added, err := ignoreRuns(env.Dir)
		if err != nil {
			return err
		}
		if added {
			fmt.Fprintf(stdout, "added %s to .gitignore\n", ignoreEntry)
		}
	}
	fmt.Fprintln(stdout, "next: gate plan, then gate run --serial --label reference, then gate run")
	return nil
}

func initContent(ctx context.Context, env Env, from string, stderr io.Writer) ([]byte, string, error) {
	if from != "" {
		source, arg, err := env.Registry.source(from)
		if err != nil {
			return nil, "", err
		}
		return fromSource(ctx, env, source, arg, from)
	}
	if detected := detect(env.Dir); detected != "" {
		source, arg, err := env.Registry.source(detected)
		if err == nil {
			data, summary, err := fromSource(ctx, env, source, arg, detected)
			if err == nil {
				return data, summary, nil
			}
			fmt.Fprintf(stderr, "gate: %s: %v; writing a starter file instead\n", detected, err)
		}
	}
	return gatefile.Starter(), "a commented starter file; replace its commands with yours", nil
}

func fromSource(ctx context.Context, env Env, source port.StepSource, arg, spec string) ([]byte, string, error) {
	g, err := source.Gate(ctx, env.Dir, arg)
	if err != nil {
		return nil, "", err
	}
	if err := plan.Validate(g); err != nil {
		return nil, "", fmt.Errorf("%s produced an invalid gate: %w", spec, err)
	}
	data, err := gatefile.Encode(port.Config{Gates: []port.Gate{g}})
	if err != nil {
		return nil, "", err
	}
	return data, fmt.Sprintf("gate %s, %d steps from %s", g.Name, len(g.Steps), spec), nil
}

func detect(dir string) string {
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return "mise:" + defaultGate
		}
	}
	return ""
}

func ignoreRuns(dir string) (bool, error) {
	path := filepath.Join(dir, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case ".gate", ".gate/", "/.gate", "/.gate/":
			return false, nil
		}
	}
	prefix := ""
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		prefix = "\n"
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	if _, err := f.WriteString(prefix + ignoreEntry + "\n"); err != nil {
		_ = f.Close()
		return false, err
	}
	return true, f.Close()
}
