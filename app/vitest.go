package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var vitestCommand = command{
	name: "vitest", args: "run ...",
	summary: "Run a Vitest suite on the files a change reaches, or all of it.",
	about: "shinsoku vitest run [--all] [--base <rev>] [--cwd <dir>] [-- <vitest flags>]\n" +
		"    runs only the test files that vitest list --changed names for the change since the merge base with the default\n" +
		"    branch, and everything when that cannot be proved. --all runs everything. Every run prints scope all: <why>\n" +
		"    when it runs everything, and which files it selected otherwise.",
	options: []option{cwdOption},
}

var vitestRunForm = command{name: "vitest run", options: []option{
	{[]string{"all"}, "", "run every test file"},
	baseOption,
	cwdOption,
}}

func vitestCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return helpError{vitestCommand}
	}
	switch args[0] {
	case "run":
		return vitestRunCmd(ctx, env, args[1:], stdout)
	case "-h", "--help", "help":
		return helpError{vitestCommand}
	}
	return badUsage(fmt.Sprintf("unknown vitest command %q: use run", args[0]))
}

func vitestRunCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	flags, vitestArgs := splitDashDash(args)
	fs := flagSet(vitestRunForm)
	all := fs.Bool("all", false, "")
	base := fs.String("base", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(vitestRunForm, fs, flags)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("vitest run takes no arguments; pass Vitest flags after --")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	files, why := vitestSelect(ctx, env, *all, *base)
	if why != "" {
		fmt.Fprintf(stdout, "scope    all: %s\n", why)
		return vitestExec(ctx, env, stdout, nil, vitestArgs)
	}
	if len(files) == 0 {
		fmt.Fprintln(stdout, "affected 0 test files: NOTHING AFFECTED")
		return nil
	}
	fmt.Fprintf(stdout, "affected %s: %s\n", plural(len(files), "test file"), strings.Join(files, " "))
	return vitestExec(ctx, env, stdout, files, vitestArgs)
}

func vitestSelect(ctx context.Context, env Env, all bool, base string) ([]string, string) {
	if all {
		return nil, "--all"
	}
	name, err := defaultBase(ctx, env)
	if err != nil && base == "" {
		return nil, "no base revision: the default branch is unknown (fix: pass --base <rev>)"
	}
	if why := fullRunEvent(env, name); why != "" {
		return nil, why
	}
	if base == "" {
		base = name
	}
	ch, err := env.Registry.Repo.Changes(ctx, env.Dir, base)
	if err != nil {
		return nil, "the changed files cannot be read: " + err.Error()
	}
	if ch.Unknown != "" {
		return nil, ch.Unknown
	}
	changed := make([]string, 0, len(ch.Files))
	for _, f := range ch.Files {
		if f != stateDir && !strings.HasPrefix(f, stateDir+"/") {
			changed = append(changed, f)
		}
	}
	if why := vitestWidening(env.Dir, changed); why != "" {
		return nil, why
	}
	listed, err := vitestList(ctx, env, ch.Base)
	if err != nil {
		return nil, "vitest list failed: " + err.Error()
	}
	return listed, ""
}

var vitestSourceExts = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".vue", ".svelte"}

var vitestLockfiles = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "package.json"}

var vitestConfigPrefixes = []string{"vitest.config.", "vitest.workspace.", "vite.config.", "tsconfig", "jsconfig", ".babelrc", "babel.config.", ".swcrc", "swc.config.", ".env"}

var vitestFixtureDirs = []string{"__fixtures__", "fixtures", "testdata"}

func vitestWidening(dir string, changed []string) string {
	setup, setupWhy := vitestSetupPaths(dir)
	for _, f := range changed {
		base := path.Base(f)
		switch {
		case slices.Contains(vitestLockfiles, base):
			return f + " is a lockfile or package manifest"
		case slices.ContainsFunc(vitestConfigPrefixes, func(p string) bool { return strings.HasPrefix(base, p) }):
			return f + " is a runner, build or TypeScript config"
		case strings.HasPrefix(f, ".github/workflows/") || base == ".gitlab-ci.yml":
			return f + " is a CI workflow"
		case slices.ContainsFunc(strings.Split(path.Dir(f), "/"), func(s string) bool { return slices.Contains(vitestFixtureDirs, s) }):
			return f + " is a fixture a test may read through fs"
		case slices.ContainsFunc(setup, func(s string) bool { return f == s || strings.HasPrefix(f, s+"/") }):
			return f + " is a setupFiles or globalSetup file"
		case !slices.Contains(vitestSourceExts, path.Ext(f)):
			return f + " is not a script the module graph maps"
		}
	}
	if setupWhy != "" && len(changed) > 0 {
		return setupWhy
	}
	return ""
}

var (
	vitestConfigNames = []string{"vitest.config", "vite.config"}
	vitestConfigExts  = []string{".ts", ".mts", ".cts", ".js", ".mjs", ".cjs"}
	vitestSetupKey    = regexp.MustCompile(`(?s)\b(setupFiles|globalSetup)\s*:\s*(\[[^\]]*\]|'[^']*'|"[^"]*"|` + "`[^`]*`" + `|[A-Za-z_$][\w$.]*)`)
	vitestQuoted      = regexp.MustCompile(`'([^']*)'|"([^"]*)"|` + "`([^`]*)`")
)

func vitestSetupPaths(dir string) ([]string, string) {
	var out []string
	why := ""
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == stateDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !vitestIsConfig(d.Name()) {
			return nil
		}
		text, err := os.ReadFile(p)
		if err != nil {
			why = d.Name() + " cannot be read, so its setup files are unknown"
			return nil
		}
		rel, err := filepath.Rel(dir, filepath.Dir(p))
		if err != nil {
			why = d.Name() + " is outside the project"
			return nil
		}
		for _, m := range vitestSetupKey.FindAllStringSubmatch(string(text), -1) {
			quoted := vitestQuoted.FindAllStringSubmatch(m[2], -1)
			if len(quoted) == 0 {
				why = d.Name() + " names " + m[1] + " by an expression, so its files are unknown"
				continue
			}
			for _, q := range quoted {
				if v := q[1] + q[2] + q[3]; v != "" {
					out = append(out, path.Clean(path.Join(filepath.ToSlash(rel), filepath.ToSlash(v))))
				}
			}
		}
		return nil
	})
	return out, why
}

func vitestIsConfig(name string) bool {
	for _, n := range vitestConfigNames {
		for _, ext := range vitestConfigExts {
			if name == n+ext {
				return true
			}
		}
	}
	return false
}

func vitestLauncher(dir string) []string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return []string{"npx", "vitest"}
	}
	for d := abs; ; d = filepath.Dir(d) {
		script := filepath.Join(d, "node_modules", "vitest", "vitest.mjs")
		if info, err := os.Stat(script); err == nil && !info.IsDir() {
			return []string{"node", script}
		}
		if filepath.Dir(d) == d {
			return []string{"npx", "vitest"}
		}
	}
}

func vitestList(ctx context.Context, env Env, base string) ([]string, error) {
	argv := append(vitestLauncher(env.Dir), "list", "--changed", base, "--filesOnly", "--json")
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = env.Dir, env.Environ
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(tail(errOut.String())))
	}
	var entries []struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &entries); err != nil {
		return nil, fmt.Errorf("the listing is not JSON: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.File == "" {
			return nil, fmt.Errorf("the listing has an entry with no file")
		}
		rel, err := filepath.Rel(env.Dir, e.File)
		if err != nil {
			rel = e.File
		}
		files = append(files, filepath.ToSlash(rel))
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

func vitestExec(ctx context.Context, env Env, stdout io.Writer, files, args []string) error {
	argv := append(vitestLauncher(env.Dir), "run")
	argv = append(argv, args...)
	argv = append(argv, files...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = env.Dir, env.Environ
	cmd.Stdout, cmd.Stderr = stdout, stdout
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return errFailed
		}
		return err
	}
	return nil
}
