package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/core/compare"
	"github.com/versatile-sh/shinsoku/core/plan"
	"github.com/versatile-sh/shinsoku/core/shadow"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func shadowCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "status" {
		return shadowStatusCmd(env, args[1:], stdout, stderr)
	}
	c, _ := findCommand("shadow")
	fs := flagSet(c)
	jobsText := defaultConcurrency(env.CPUs)
	fs.StringVar(&jobsText, "concurrency", jobsText, "")
	fs.StringVar(&jobsText, "jobs", jobsText, "")
	var since string
	fs.StringVar(&since, "base", "", "")
	fs.StringVar(&since, "since", "", "")
	independent := fs.Bool("independent-full", false, "")
	confirm := fs.Bool("confirm", true, "")
	executorName := fs.String("executor", "local", "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage(fmt.Sprintf("shadow takes no task names, got %s (see shinsoku shadow --help)", strings.Join(positional, " ")))
	}
	jobs, err := concurrency(jobsText, env.CPUs)
	if err != nil {
		return err
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	executor, ok := env.Registry.Executors[*executorName]
	if !ok {
		return badUsage(fmt.Sprintf("unknown executor %q, known: %s", *executorName, strings.Join(slices.Sorted(maps.Keys(env.Registry.Executors)), ", ")))
	}
	if since == "" {
		if since, err = defaultBase(ctx, env); err != nil {
			return err
		}
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, *name)
	if err != nil {
		return err
	}
	sel, err := selectSteps(ctx, env, g, since, true)
	if err != nil {
		return err
	}
	base := runSpec{inputs: g, order: ids(g), jobs: jobs, executor: executor}
	selSpec := base
	selSpec.gate, selSpec.only, selSpec.onlyTests, selSpec.unaffected, selSpec.selection, selSpec.label = sel.gate, sel.only, sel.onlyTests, sel.unaffected(), sel.selection, "shadow-selected"
	selRep, selDir, err := execute(ctx, env, selSpec, stdout, stderr)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now, _ := env.Registry.Repo.Head(ctx, env.Dir)
	if err := sameTree(selRep.Git, &now); err != nil {
		return refused(stderr, err)
	}
	fullSpec := base
	fullSpec.gate, fullSpec.label = freshGate(env.Registry, g), "shadow-full"
	if !*independent {
		fullSpec.reuse = newReuse(selDir, selRep)
	}
	fullRep, fullDir, err := execute(ctx, env, fullSpec, stdout, stderr)
	if err != nil {
		return err
	}
	if ctx.Err() != nil || fullRep.Status == schema.StatusCancelled || selRep.Status == schema.StatusCancelled {
		return refused(stderr, errors.New("shadow was cancelled, so nothing was written to the ledger"))
	}
	after, _ := env.Registry.Repo.Head(ctx, env.Dir)
	if err := sameTree(selRep.Git, &after); err != nil {
		return refused(stderr, err)
	}
	if err := sameInputs(selRep.Inputs, fullRep.Inputs); err != nil {
		return refused(stderr, err)
	}
	selSide, err := side(selRep, selDir, env.Registry)
	if err != nil {
		return err
	}
	fullSide, err := side(fullRep, fullDir, env.Registry)
	if err != nil {
		return err
	}
	steps := shadow.Compare(sel.selection.Steps, selSide, fullSide)
	if disputed := shadow.Disputed(steps); *confirm && len(disputed) > 0 {
		again, err := confirmRuns(ctx, env, base, g, sel, selRep, selSide, disputed, stdout, stderr)
		if errors.Is(err, errRefused) {
			return refused(stderr, err)
		}
		if err != nil {
			return err
		}
		steps = shadow.Confirm(steps, again)
	}
	steps = unfreshProvesNothing(env.Registry, g, steps)
	entry := schema.ShadowEntry{
		Schema: schema.LedgerSchema, Time: env.Now().UTC(), Gate: g.Name, Base: sel.selection.Base, Since: since,
		Changed: sel.selection.Changed, ChangedHash: sel.selection.ChangedHash, SelectedRun: selRep.Name, FullRun: fullRep.Name, Steps: steps,
	}
	entry.Commit, entry.Tree = fullRep.Git.Head, fullRep.Git.Tree
	ledger := env.ledger()
	if err := ledger.Append(entry); err != nil {
		return err
	}
	bad := printShadow(stdout, entry, sel.changed)
	fmt.Fprintf(stdout, "ledger %s; full run %s\n", shownPath(env, ledger.Path), strings.ToUpper(string(fullRep.Status)))
	if bad > 0 || !fullRep.Passed() {
		return errFailed
	}
	return nil
}

type freshener interface {
	Fresh(step port.Step) port.Step
}

type replayer interface {
	Replays(step port.Step) bool
}

const unfreshReason = "its full run could not be made fresh (-count=1), so go test may replay results from its cache and an agreement proves nothing"

func unfreshProvesNothing(reg Registry, g port.Gate, steps []schema.ShadowStep) []schema.ShadowStep {
	for i, s := range steps {
		if s.Verdict != schema.VerdictAgree {
			continue
		}
		at := slices.IndexFunc(g.Steps, func(st port.Step) bool { return st.ID == s.ID })
		if at < 0 || g.Steps[at].Split == nil {
			continue
		}
		r, ok := reg.Splitters[g.Steps[at].Split.By].(replayer)
		if !ok {
			continue
		}
		f, ok := reg.Splitters[g.Steps[at].Split.By].(freshener)
		if !ok || r.Replays(f.Fresh(g.Steps[at])) {
			steps[i].Verdict, steps[i].Reason = schema.VerdictUnproven, unfreshReason
		}
	}
	return steps
}

func freshGate(reg Registry, g port.Gate) port.Gate {
	out := g
	out.Steps = slices.Clone(g.Steps)
	for i, st := range out.Steps {
		if st.Split == nil {
			continue
		}
		if f, ok := reg.Splitters[st.Split.By].(freshener); ok {
			out.Steps[i] = f.Fresh(st)
		}
	}
	return out
}

func side(r schema.Report, dir port.RunDir, reg Registry) (shadow.Side, error) {
	tests, err := resultsOf(r, dir, reg)
	if err != nil {
		return shadow.Side{}, err
	}
	return shadow.Side{Steps: r.Steps, Tests: tests}, nil
}

func sameTree(a, b *schema.Git) error {
	if why := compare.TreeDiff(a, b); why != "" {
		return fmt.Errorf("%s, so nothing was written to the ledger (fix: run shadow in a git repository with a commit, let steps write only to ignored files or $TMPDIR, and leave the tree alone while it runs)", why)
	}
	return nil
}

func sameInputs(a, b string) error {
	if why := compare.InputsDiff(a, b); why != "" {
		return fmt.Errorf("%s, so nothing was written to the ledger (fix: keep the go toolchain, go env and step env unchanged while shadow runs)", why)
	}
	return nil
}

func confirmRuns(ctx context.Context, env Env, base runSpec, g port.Gate, sel selected, ref schema.Report, selSide shadow.Side, disputed []string, stdout, stderr io.Writer) ([]schema.ShadowStep, error) {
	fullGate, err := plan.Select(freshGate(env.Registry, g), disputed)
	if err != nil {
		return nil, err
	}
	fullSpec := base
	fullSpec.gate, fullSpec.order, fullSpec.label = fullGate, ids(fullGate), "shadow-confirm-full"
	fullRep, fullDir, err := execute(ctx, env, fullSpec, stdout, stderr)
	if err != nil {
		return nil, err
	}
	if err := confirmed(ctx, fullRep, ref); err != nil {
		return nil, err
	}
	fullSide, err := side(fullRep, fullDir, env.Registry)
	if err != nil {
		return nil, err
	}
	var ran []string
	inSelection := map[string]bool{}
	for _, s := range sel.gate.Steps {
		inSelection[s.ID] = true
	}
	for _, id := range disputed {
		if inSelection[id] {
			ran = append(ran, id)
		}
	}
	again := shadow.Side{Tests: map[string]compare.Group{}}
	for _, r := range selSide.Steps {
		if r.Status == schema.StatusUnaffected && slices.Contains(disputed, r.ID) {
			again.Steps = append(again.Steps, r)
		}
	}
	if len(ran) > 0 {
		selGate, err := plan.Select(sel.gate, ran)
		if err != nil {
			return nil, err
		}
		selSpec := base
		selSpec.gate, selSpec.order, selSpec.only, selSpec.onlyTests, selSpec.label = selGate, ids(selGate), sel.only, sel.onlyTests, "shadow-confirm-selected"
		selRep, selDir, err := execute(ctx, env, selSpec, stdout, stderr)
		if err != nil {
			return nil, err
		}
		if err := confirmed(ctx, selRep, ref); err != nil {
			return nil, err
		}
		rerun, err := side(selRep, selDir, env.Registry)
		if err != nil {
			return nil, err
		}
		again.Steps = append(again.Steps, rerun.Steps...)
		again.Tests = rerun.Tests
	}
	var decisions []schema.StepSelection
	for _, d := range sel.selection.Steps {
		if slices.Contains(disputed, d.ID) {
			decisions = append(decisions, d)
		}
	}
	return shadow.Compare(decisions, again, fullSide), nil
}

func confirmed(ctx context.Context, r, ref schema.Report) error {
	if ctx.Err() != nil || r.Status == schema.StatusCancelled {
		return fmt.Errorf("%w: shadow was cancelled, so nothing was written to the ledger", errRefused)
	}
	if err := sameTree(ref.Git, r.Git); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	if err := sameInputs(ref.Inputs, r.Inputs); err != nil {
		return fmt.Errorf("%w: %w", errRefused, err)
	}
	return nil
}

var errRefused = errors.New("the confirming rerun proves nothing")

func refused(stderr io.Writer, err error) error {
	fmt.Fprintf(stderr, "shinsoku: %v\n", err)
	return errFailed
}

func printShadow(w io.Writer, e schema.ShadowEntry, changed []string) int {
	bad, unproven := 0, 0
	var saved int64
	for _, s := range e.Steps {
		saved += s.SavedMS
		label := strings.ToUpper(s.Verdict)
		line := fmt.Sprintf("%-6s %s  selection %s, %s vs full %s", label, s.ID, s.Decision, s.SelectedStatus, s.FullStatus)
		if s.SavedMS != 0 {
			line += ", " + savedText(s.SavedMS)
		}
		if s.Reason != "" {
			line += ": " + s.Reason
		}
		fmt.Fprintln(w, line)
		if s.Verdict == schema.VerdictMiss || s.Verdict == schema.VerdictDiffer {
			bad++
			fmt.Fprintf(w, "       changed: %s\n", names(changed))
		}
		if s.Verdict == schema.VerdictUnproven {
			unproven++
		}
	}
	switch {
	case bad > 0:
		fmt.Fprintf(w, "MISS: the selection disagreed with the full run on %s of %d; their streaks are reset\n", plural(bad, "step"), len(e.Steps))
	case unproven > 0:
		fmt.Fprintf(w, "UNPROVEN: %s of %d could not be compared; their streaks are unchanged\n", plural(unproven, "step"), len(e.Steps))
	default:
		fmt.Fprintf(w, "AGREE: the selection matched the full run on every step; against the full run it %s\n", savedText(saved))
	}
	return bad + unproven
}

func savedText(ms int64) string {
	if ms < 0 {
		return "took " + textDuration(-ms) + " longer"
	}
	return "saved " + textDuration(ms)
}

func names(list []string) string {
	const shown = 10
	if len(list) == 0 {
		return "none"
	}
	if len(list) <= shown {
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(list[:shown], ", "), len(list)-shown)
}

func shownPath(env Env, path string) string {
	rel, err := filepath.Rel(env.Dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

type standingJSON struct {
	ID         string   `json:"id"`
	Streak     int      `json:"streak"`
	Trusted    bool     `json:"trusted"`
	Total      int      `json:"total"`
	Agreements int      `json:"agreements"`
	Misses     int      `json:"misses"`
	Flaky      []string `json:"flaky"`
	SavedMS    int64    `json:"saved_ms"`
	LastMiss   string   `json:"last_miss,omitempty"`
}

func shadowStatusCmd(env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("shadow")
	c.name, c.args, c.summary, c.about = "shadow status", "", "Per task: agreements in a row since the last miss, whether that reaches trust, misses, flakes and the time saved.", ""
	c.options = []option{{[]string{"json"}, "", "print JSON"}, gateOption, cwdOption}
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("shadow status takes no arguments (see shinsoku shadow status --help)")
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
	ledger := env.ledger()
	entries, err := ledger.Load()
	if err != nil {
		return err
	}
	standings := shadow.Standings(entries, g.Name)
	out := make([]standingJSON, 0, len(standings))
	for _, s := range standings {
		out = append(out, standingJSON{ID: s.ID, Streak: s.Streak, Trusted: g.Trust > 0 && s.Streak >= g.Trust, Total: s.Total, Agreements: s.Agreements, Misses: s.Misses, Flaky: append([]string{}, s.Flakes...), SavedMS: s.SavedMS, LastMiss: s.LastMiss})
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"gate": g.Name, "trust": g.Trust, "ledger": shownPath(env, ledger.Path), "steps": out})
	}
	trust := "never trusted (no trust in the configuration)"
	if g.Trust > 0 {
		trust = fmt.Sprintf("trusted at %d agreements in a row", g.Trust)
	}
	fmt.Fprintf(stdout, "gate %s: %s; ledger %s\n", g.Name, trust, shownPath(env, ledger.Path))
	if len(out) == 0 {
		fmt.Fprintln(stdout, "no shadow run yet (run: shinsoku shadow)")
		return nil
	}
	width := len("step")
	for _, s := range out {
		width = max(width, len(s.ID))
	}
	fmt.Fprintf(stdout, "%-*s  %6s  %7s  %10s  %6s  %5s  %s\n", width, "step", "streak", "trusted", "agreements", "misses", "flaky", "saved")
	for _, s := range out {
		trusted := "no"
		if s.Trusted {
			trusted = "yes"
		}
		fmt.Fprintf(stdout, "%-*s  %6d  %7s  %10d  %6d  %5d  %s\n", width, s.ID, s.Streak, trusted, s.Agreements, s.Misses, len(s.Flaky), textDuration(s.SavedMS))
	}
	for _, s := range out {
		if s.LastMiss != "" {
			fmt.Fprintf(stdout, "last miss  %s  %s\n", s.ID, s.LastMiss)
		}
		for _, f := range s.Flaky {
			fmt.Fprintf(stdout, "flaky      %s  %s\n", s.ID, f)
		}
	}
	return nil
}
