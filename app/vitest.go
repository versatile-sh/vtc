package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/port"
)

var vitestCommand = command{
	name: "vitest", args: "run ...",
	summary: "Run a Vitest suite on the files a change reaches, or all of it.",
	about: "vtc vitest run [--all] [--base <rev>] [--cwd <dir>] [-- <vitest flags>]\n" +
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
	if *all && *base != "" {
		return badUsage("vitest run --all runs every test file: drop --base")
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
	if why := fullRunEvent(env, func() string { return name }); why != "" {
		return nil, why
	}
	if base == "" {
		base = name
		if why := nothingNewOnDefault(ctx, env, base); why != "" {
			return nil, why
		}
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
		case vitestGone(dir, f):
			return f + " was deleted or renamed, so no module graph holds it"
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "the project folder cannot be opened: " + err.Error()
	}
	defer func() { _ = root.Close() }()
	fsys := root.FS()
	var out []string
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == stateDir || d.Name() == legacyStateDir {
				return fs.SkipDir
			}
			return nil
		}
		if !vitestIsConfig(d.Name()) {
			return nil
		}
		text, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		for _, m := range vitestSetupKey.FindAllStringSubmatch(string(text), -1) {
			quoted := vitestQuoted.FindAllStringSubmatch(m[2], -1)
			if len(quoted) == 0 {
				return fmt.Errorf("%s names %s by an expression, so its files are unknown", p, m[1])
			}
			for _, q := range quoted {
				if v := q[1] + q[2] + q[3]; v != "" {
					out = append(out, path.Clean(path.Join(path.Dir(p), v)))
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, "the setup files cannot be read: " + err.Error()
	}
	return out, ""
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

func vitestRun(ctx context.Context, env Env, argv []string, log string) (int, error) {
	scratch := filepath.Join(filepath.Dir(log), "tmp")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		return -1, err
	}
	out := (local.Executor{Environ: env.Environ}).Execute(ctx, port.Invocation{
		Step:   port.Step{Run: []string{quoteShell(argv)}},
		Dir:    env.Dir,
		Log:    log,
		TmpDir: scratch,
	})
	if out.ExitCode < 0 {
		reason := out.Reason
		if reason == "" {
			reason = "vitest did not exit"
		}
		return out.ExitCode, errors.New(reason)
	}
	return out.ExitCode, nil
}

func vitestList(ctx context.Context, env Env, base string) ([]string, error) {
	tmp, err := os.MkdirTemp(env.temp(), "vitest-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	argv := append(vitestLauncher(env.Dir), "list", "--changed", base, "--filesOnly", "--json="+filepath.Join(tmp, "list.json"))
	code, err := vitestRun(ctx, env, argv, filepath.Join(tmp, "log.txt"))
	root, rootErr := os.OpenRoot(tmp)
	if rootErr != nil {
		return nil, rootErr
	}
	defer func() { _ = root.Close() }()
	if err != nil {
		return nil, err
	}
	if code != 0 {
		logText, _ := root.ReadFile("log.txt")
		return nil, fmt.Errorf("it exited %d: %s", code, strings.TrimSpace(tail(string(logText))))
	}
	raw, err := root.ReadFile("list.json")
	if err != nil {
		return nil, fmt.Errorf("it wrote no listing: %w", err)
	}
	var entries []struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &entries); err != nil {
		return nil, fmt.Errorf("the listing is not JSON: %w", err)
	}
	project, err := filepath.EvalSymlinks(env.Dir)
	if err != nil {
		project = env.Dir
	}
	files := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.File == "" {
			return nil, errors.New("the listing has an entry with no file")
		}
		rel, ok := relativeTo(e.File, project, env.Dir)
		if !ok {
			return nil, fmt.Errorf("the listing names %s, outside the project", e.File)
		}
		files = append(files, rel)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func relativeTo(file string, roots ...string) (string, bool) {
	for _, root := range roots {
		rel, err := filepath.Rel(root, file)
		if err == nil && rel != ".." && !strings.HasPrefix(filepath.ToSlash(rel), "../") {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

func tail(s string) string {
	if len(s) > 400 {
		return s[len(s)-400:]
	}
	return s
}

func vitestExec(ctx context.Context, env Env, stdout io.Writer, files, args []string) error {
	tmp, err := os.MkdirTemp(env.temp(), "vitest-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	argv := append(vitestLauncher(env.Dir), "run")
	argv = append(argv, args...)
	argv = append(argv, files...)
	code, runErr := vitestRun(ctx, env, argv, filepath.Join(tmp, "log.txt"))
	if root, err := os.OpenRoot(tmp); err == nil {
		if f, err := root.Open("log.txt"); err == nil {
			_, _ = io.Copy(stdout, f)
			_ = f.Close()
		}
		_ = root.Close()
	}
	if runErr != nil {
		return runErr
	}
	if code != 0 {
		return errFailed
	}
	return nil
}

func vitestGone(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return errors.Is(err, fs.ErrNotExist)
}
