package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/report/term"
	"github.com/versatile-sh/vtc/internal/ui"
)

const defaultUIAddr = "127.0.0.1:7357"

var uiCommand = command{
	name: "ui", example: "vtc ui --addr 127.0.0.1:7357",
	summary: "Serve the local web app over the run records: runs, shards, tests, flaky tests, findings and their prompts.",
	about: "Reads .vtc/runs/ and the shard records, as vtc runs and vtc flaky do, and serves the pages on a loopback address\n" +
		"only. It writes nothing but its own ledgers under .vtc/ui/: the numbers it gives runs and findings, the findings you\n" +
		"ignore and the prompts you hand to a coding agent. Nothing leaves the machine.",
	options: []option{
		{[]string{"addr"}, "<host:port>", "the loopback address to listen on (default " + defaultUIAddr + "; port 0 picks a free one)"},
		cwdOption,
	},
}

var insightCommand = command{
	name: "insight", args: "[n]", example: "vtc insight 3 --prompt",
	summary: "List the findings vtc ui shows, or print the prompt of one for a coding agent.",
	about: "Numbers every finding of the runs on the default branch in the last 30 days, as vtc ui does, and keeps the numbers\n" +
		"in .vtc/ui/findings.json. With a number it prints that finding; --prompt prints its prompt as Markdown, the text the\n" +
		"Copy prompt button of vtc ui copies.",
	options: []option{
		{[]string{"prompt"}, "", "print the prompt of the finding as Markdown"},
		{[]string{"ignore"}, "", "mark the finding ignored"},
		{[]string{"reopen"}, "", "mark an ignored finding open again"},
		jsonOption, cwdOption,
	},
}

func (env Env) uiSource(ctx context.Context) ui.Source {
	dir := env.Dir
	p := ui.Project{Name: filepath.Base(dir), Dir: dir, DefaultBranch: "main", Branch: gitrepo.Branch(ctx, dir), Gates: []string{}}
	if b, err := (gitrepo.Repo{}).DefaultBranch(ctx, dir); err == nil {
		p.DefaultBranch = strings.TrimPrefix(b, "origin/")
	}
	p.Module = modulePath(filepath.Join(dir, "go.mod"))
	if url, name, ok := webRemote(gitrepo.RemoteURL(ctx, dir)); ok {
		p.Remote, p.Name = url, name
	}
	if cfg, err := loadConfig(env); err == nil {
		p.Config = env.Registry.Formats[0].File()
		for _, g := range cfg.Gates {
			p.Gates = append(p.Gates, g.Name)
		}
	}
	return ui.Source{
		Root: env.store().Root, State: filepath.Join(dir, ".vtc", "ui"), Project: p, Now: env.Now,
		Git: gitCLI{dir: dir},
		Flaky: func() ([]ui.FlakyTest, error) {
			found, err := env.flakyTests()
			out := make([]ui.FlakyTest, len(found))
			for i, f := range found {
				out[i] = ui.FlakyTest{Name: f.Name, Failed: f.Failed, Runs: f.Runs, Source: f.Source, Last: f.Last, Label: f.Label}
			}
			return out, err
		},
	}
}

var remotePattern = regexp.MustCompile(`^(?:https://|ssh://git@|git@)([A-Za-z0-9.-]+)[:/]([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

func webRemote(remote string) (url, name string, ok bool) {
	m := remotePattern.FindStringSubmatch(remote)
	if m == nil {
		return "", "", false
	}
	return "https://" + m[1] + "/" + m[2] + "/" + m[3], m[2] + "/" + m[3], true
}

type gitCLI struct{ dir string }

func (g gitCLI) IsAncestor(ctx context.Context, commit, branch string) bool {
	return gitrepo.IsAncestor(ctx, g.dir, commit, branch)
}

func (g gitCLI) Subject(ctx context.Context, commit string) string {
	return gitrepo.Subject(ctx, g.dir, commit)
}

func uiCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	c := uiCommand
	fs := flagSet(c)
	addr := fs.String("addr", defaultUIAddr, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("ui takes no arguments (see vtc help ui)")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return badUsage(fmt.Sprintf("--addr %q is not host:port", *addr))
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return badUsage(fmt.Sprintf("--addr %q is not a loopback address: vtc ui serves this machine only", *addr))
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *addr)
	if err != nil {
		return err
	}
	src := env.uiSource(ctx)
	src.Errors = stderr
	srv := &http.Server{Handler: ui.New(src).Handler(), ReadHeaderTimeout: 10 * time.Second}
	fmt.Fprintf(stdout, "vtc ui: http://%s/ (Ctrl+C stops it)\n", ln.Addr())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
		return nil
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func insightCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := insightCommand
	fs := flagSet(c)
	prompt := fs.Bool("prompt", false, "")
	ignore := fs.Bool("ignore", false, "")
	reopen := fs.Bool("reopen", false, "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	ref, err := oneOptional(positional, "finding number")
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	app := ui.New(env.uiSource(ctx))
	all, err := app.Findings()
	if err != nil {
		return err
	}
	if ref == "" {
		if *prompt || *ignore || *reopen {
			return badUsage("--prompt, --ignore and --reopen need a finding number (vtc insight lists them)")
		}
		if *asJSON {
			return printJSON(stdout, map[string]any{"schema": "vtc.insights/1", "findings": all})
		}
		if len(all) == 0 {
			fmt.Fprintln(stdout, "no finding in the runs of the last 30 days (fix: vtc run)")
			return nil
		}
		rows := make([][]string, len(all))
		for i, f := range all {
			rows[i] = []string{strconv.Itoa(f.N), f.State, f.Kind, f.Title, f.Impact}
		}
		term.Table(stdout, term.PaletteFor(stdout, env.Environ), []term.Col{{Head: "N", Right: true}, {Head: "STATE"}, {Head: "KIND"}, {Head: "FINDING"}, {Head: "IMPACT"}}, rows, nil)
		return nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(ref, "#"))
	if err != nil {
		return badUsage(fmt.Sprintf("%q is not a finding number (vtc insight lists them)", ref))
	}
	var found *ui.Finding
	for i := range all {
		if all[i].N == n {
			found = &all[i]
		}
	}
	if found == nil {
		return coded(codeNoRun, fmt.Errorf("no finding %d in the runs of the last 30 days (fix: vtc insight lists them)", n))
	}
	switch {
	case *ignore || *reopen:
		if err := ui.SetIgnored(filepath.Join(env.Dir, ".vtc", "ui"), found.Key, *ignore); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "finding %d %s\n", n, map[bool]string{true: "ignored", false: "open again"}[*ignore])
		return nil
	case *prompt:
		p, err := app.Prompt(n)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(stdout, p)
		}
		_, err = io.WriteString(stdout, p.Markdown)
		return err
	case *asJSON:
		return printJSON(stdout, found)
	}
	fmt.Fprintf(stdout, "%02d  %s  %s\n%s\n%s\nruns #%d to #%d (%d)\n", found.N, found.State, found.Title, found.Detail, found.Impact, found.First, found.Last, len(found.Runs))
	return nil
}
