package app

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
)

var explainCommand = command{
	name: "explain", args: "<task|package|package.TestName|code>",
	summary: "Say why a task, package or test runs, or is left out, in the next run; or what an error code means.",
	about: "Asks the same selection `shinsoku run` takes: the last pass of each task on this machine, or with --affected the change since\n" +
		"--base. Tests are selected with their package. A package is matched by its import path or the end of it. A name that is a\n" +
		"task of the gate explains the task; ./name always means a package. A code such as VTC-E010 prints its cause and fix.",
	example: "shinsoku explain ./internal/store",
	options: []option{
		affectedOption, baseOption, sinceOption, forceSelectionOption, gateOption,
		{[]string{"codes"}, "", "print every error code with its exit status, cause and fix"},
		jsonOption, cwdOption,
	},
}

var testName = regexp.MustCompile(`^(.*?)(?:[. ]|^)((?:Test|Benchmark|Example|Fuzz)\w*)$`)

type explainStep struct {
	Step     string `json:"step"`
	Outcome  string `json:"outcome"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	LastPass string `json:"last_pass,omitempty"`
	PassWhen string `json:"last_pass_when,omitempty"`
}

type explainSeen struct {
	Result string    `json:"result"`
	Start  time.Time `json:"start"`
	WallMS int64     `json:"wall_ms,omitempty"`
}

type explained struct {
	Package string        `json:"package"`
	Test    string        `json:"test,omitempty"`
	Steps   []explainStep `json:"steps"`
	Seen    *explainSeen  `json:"last_run,omitempty"`
}

func explainCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := explainCommand
	fs := flagSet(c)
	var o runOptions
	fs.BoolVar(&o.affected, "affected", false, "")
	fs.StringVar(&o.base, "base", "", "")
	fs.Var(sinceValue{base: &o.base, affected: &o.affected}, "since", "")
	fs.BoolVar(&o.forceSelection, "force-selection", false, "")
	fs.StringVar(&o.gate, "gate", "", "")
	fs.BoolVar(&o.asJSON, "json", false, "")
	fs.StringVar(&o.cwd, "cwd", "", "")
	codes := fs.Bool("codes", false, "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if *codes {
		if len(positional) > 0 {
			return badUsage("explain --codes takes no arguments")
		}
		return explainCodes(stdout, o.asJSON, errorCatalog)
	}
	if len(positional) != 1 {
		return badUsage("explain takes one package or test, a task or an error code: shinsoku explain <task|package|package.TestName|code>")
	}
	if codePattern.MatchString(positional[0]) {
		class, ok := errorClassOf(ErrorCode(positional[0]))
		if !ok {
			return codedUsage(codeUnknownTarget, fmt.Sprintf("no error code %s (see shinsoku explain --codes)", positional[0]))
		}
		return explainCode(stdout, o.asJSON, class)
	}
	if err := o.check(); err != nil {
		return err
	}
	if env, err = env.at(o.cwd); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, o.gate)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == positional[0] }); i >= 0 {
		return env.explainTaskCmd(ctx, stdout, g, cfg, g.Steps[i], o)
	}
	if _, err := validateSplits(ctx, env, g); err != nil {
		return err
	}
	pkg, test, covering, err := resolveUnit(ctx, env, g, positional[0])
	if err != nil {
		return err
	}
	work, err := narrow(ctx, env, g, cfg, o)
	if err != nil {
		return err
	}
	out := explained{Package: pkg, Test: test}
	for _, s := range covering {
		out.Steps = append(out.Steps, env.explainStep(g, s, pkg, work))
	}
	out.Seen = env.lastSeen(pkg, test)
	if o.asJSON {
		return printJSON(stdout, out)
	}
	renderExplain(stdout, term.PaletteFor(stdout, env.Environ), env.Now(), out)
	return nil
}

func resolveUnit(ctx context.Context, env Env, g port.Gate, arg string) (pkg, test string, covering []port.Step, err error) {
	want := arg
	if m := testName.FindStringSubmatch(arg); m != nil {
		want, test = m[1], m[2]
	}
	if want == "" {
		return "", "", nil, badUsage(fmt.Sprintf("%q names a test without its package: use <package>.%s", arg, test))
	}
	want = strings.TrimPrefix(want, "./")
	byStep := map[string][]string{}
	var found []string
	for _, s := range g.Steps {
		l, ok := env.lister(s)
		if !ok {
			continue
		}
		pkgs, lerr := l.Packages(ctx, s, env.Dir, nil)
		if lerr != nil {
			return "", "", nil, fmt.Errorf("list the packages of %s: %w", s.ID, lerr)
		}
		byStep[s.ID] = pkgs
		for _, p := range pkgs {
			if (p == want || strings.HasSuffix(p, "/"+want)) && !slices.Contains(found, p) {
				found = append(found, p)
			}
		}
	}
	switch {
	case len(found) == 0:
		return "", "", nil, codedUsage(codeUnknownTarget, fmt.Sprintf("no package of any step matches %q (see shinsoku ls --packages)", want))
	case len(found) > 1:
		if i := slices.Index(found, want); i >= 0 {
			found = found[i : i+1]
			break
		}
		return "", "", nil, badUsage(fmt.Sprintf("%q matches %s: give more of the path", want, strings.Join(found, ", ")))
	}
	for _, s := range g.Steps {
		if slices.Contains(byStep[s.ID], found[0]) {
			covering = append(covering, s)
		}
	}
	return found[0], test, covering, nil
}

func (env Env) explainStep(g port.Gate, s port.Step, pkg string, work narrowed) explainStep {
	e := explainStep{Step: s.ID, Outcome: "runs", Decision: schema.DecisionFull}
	dec := work.decision(s.ID)
	switch {
	case dec == nil:
		e.Reason = cmp.Or(work.wholeReason(s.ID), "no selection narrows it, so the step runs whole")
	case dec.Decision == schema.DecisionUnaffected:
		e.Outcome, e.Decision, e.Reason = "skipped", dec.Decision, dec.Rule
	case dec.Decision == schema.DecisionNarrowed && !slices.Contains(dec.Units, pkg):
		e.Outcome, e.Decision, e.Reason = "skipped", dec.Decision, dec.Rule+"; not run and not passed"
	default:
		e.Decision, e.Reason = dec.Decision, dec.Rule
	}
	e.LastPass, e.PassWhen = env.lastPassOf(g, s.ID)
	return e
}

func (n narrowed) decision(id string) *schema.StepSelection {
	if n.selection == nil {
		return nil
	}
	for i := range n.selection.Steps {
		if n.selection.Steps[i].ID == id {
			return &n.selection.Steps[i]
		}
	}
	return nil
}

func (n narrowed) wholeReason(id string) string {
	for _, w := range n.whole {
		if w.id == id {
			return w.text
		}
	}
	return ""
}

func (env Env) lastPassOf(g port.Gate, id string) (run, when string) {
	rec, ok := env.passes().Load(g.Name, id)
	if !ok {
		return "", ""
	}
	if r, _, err := env.store().Load(rec.Run); err == nil {
		when = term.Ago(env.Now(), r.Start)
	}
	return rec.Run, when
}

func (env Env) lastSeen(pkg, test string) *explainSeen {
	runs, err := env.pastRuns()
	if err != nil {
		return nil
	}
	for _, run := range slices.Backward(runs) {
		for _, s := range run.report.Steps {
			got, ok := run.results(env, s)
			if !ok {
				continue
			}
			name, key, list := pkg, pkg, got.Packages
			if test != "" {
				name, key, list = pkg+"."+test, pkg+" "+test, got.Tests
			}
			for _, r := range list {
				if r.Name == name {
					return &explainSeen{Result: r.Result, Start: run.report.Start, WallMS: got.Times[key].Milliseconds()}
				}
			}
		}
	}
	return nil
}

func renderExplain(w io.Writer, p term.Palette, now time.Time, e explained) {
	name := e.Package
	if e.Test != "" {
		name += " " + e.Test
	}
	fmt.Fprintln(w, p.Bold(name))
	for _, s := range e.Steps {
		outcome := p.Green(s.Outcome)
		if s.Outcome != "runs" {
			outcome = p.Yellow(s.Outcome)
		}
		fmt.Fprintf(w, "  %-9s %s\n  %-9s %s (%s)\n  %-9s %s\n", "step", s.Step, "next run", outcome, s.Decision, "why", s.Reason)
		pass := "none recorded on this machine"
		if s.LastPass != "" {
			pass = cmp.Or(s.PassWhen, "?") + ", run " + s.LastPass
		}
		fmt.Fprintf(w, "  %-9s %s\n", "last pass", pass)
	}
	if e.Test != "" {
		fmt.Fprintf(w, "  %-9s %s\n", "note", "a test is selected with its package")
	}
	seen := "never recorded"
	if e.Seen != nil {
		seen = e.Seen.Result + ", " + term.Ago(now, e.Seen.Start)
		if e.Seen.WallMS > 0 {
			seen += ", " + term.Dur(e.Seen.WallMS)
		}
	}
	fmt.Fprintf(w, "  %-9s %s\n", "last run", seen)
}
