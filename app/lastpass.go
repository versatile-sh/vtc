package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/core/affect"
	"github.com/versatile-sh/vtc/core/shadow"
	"github.com/versatile-sh/vtc/internal/fingerprint"
	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type snapshotter interface {
	Snapshot(ctx context.Context, dir string) (schema.Git, map[string]string, bool)
}

type lastPass struct {
	gate      string
	git       schema.Git
	files     map[string]string
	keys      map[string]string
	inherited map[string]string
	steps     map[string]port.Step
	start     time.Time
}

func (env Env) passes() fs.Passes {
	env.migrateState()
	return fs.Passes{Root: filepath.Join(env.Dir, stateDir, "passed")}
}

func lastPassTask(s port.Step) bool {
	return s.Select != nil && s.Select.By == gotestselect.Name && s.Split != nil && s.Split.By == s.Select.By && s.Isolate == ""
}

func snapshotFor(ctx context.Context, env Env, g port.Gate) *lastPass {
	if g.Trust <= 0 || !slices.ContainsFunc(g.Steps, lastPassTask) {
		return nil
	}
	snap, ok := env.Registry.Repo.(snapshotter)
	if !ok {
		return nil
	}
	start := time.Now()
	if env.Now != nil {
		start = env.Now()
	}
	git, files, ok := snap.Snapshot(ctx, env.Dir)
	if !ok || git.Tree == "" || files == nil {
		return nil
	}
	lp := &lastPass{gate: g.Name, git: git, files: files, keys: map[string]string{}, inherited: map[string]string{}, steps: map[string]port.Step{}, start: start}
	for _, s := range g.Steps {
		if lastPassTask(s) {
			lp.keys[s.ID] = passKey(ctx, env, g, s)
			lp.inherited[s.ID] = inheritedSum(env, g, s)
			lp.steps[s.ID] = s
		}
	}
	return lp
}

func (lp *lastPass) capture() map[string]bool {
	if lp == nil {
		return nil
	}
	out := map[string]bool{}
	for id := range lp.keys {
		out[id] = true
	}
	return out
}

func passKey(ctx context.Context, env Env, g port.Gate, s port.Step) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "definition %s\n%s\n", fingerprint.Definition(s), inputsHash(ctx, env, port.Gate{Steps: []port.Step{s}}))
	for _, kv := range fingerprint.Toolchain(env.Environ, s.Env, g.IgnoreEnv) {
		fmt.Fprintf(sum, "env %q\n", kv)
	}
	return "sha256-" + hex.EncodeToString(sum.Sum(nil))
}

func changedSince(old, now map[string]string) []string {
	var out []string
	for p, d := range now {
		if old[p] != d {
			out = append(out, p)
		}
	}
	for p := range old {
		if _, ok := now[p]; !ok {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func selectSinceLastPass(ctx context.Context, env Env, g port.Gate, lp *lastPass) (selected, error) {
	entries, err := env.ledger().Load()
	if err != nil {
		return selected{}, err
	}
	var invalid error
	ask := func(step port.Step, changed []string) port.Selection {
		answer, err := env.Registry.Selectors[step.Select.By].Select(ctx, port.SelectRequest{Step: step, Root: env.Dir, Changed: changed, Strict: true})
		switch {
		case errors.Is(err, port.ErrInvalid):
			invalid = err
			return port.Selection{All: true, Reason: err.Error()}
		case err != nil:
			return port.Selection{All: true, Reason: "the selector failed: " + err.Error()}
		}
		return answer
	}
	passes := env.passes()
	changed := map[string]bool{}
	pending := map[string]map[string][]string{}
	decisions := make([]schema.StepSelection, 0, len(g.Steps))
	for _, s := range g.Steps {
		if !lastPassTask(s) {
			decisions = append(decisions, schema.StepSelection{ID: s.ID, Decision: schema.DecisionAffected, Rule: "not a go test task split and selected by gotest, so it runs whole"})
			continue
		}
		if _, err := env.Registry.selector(s.Select.By); err != nil {
			return selected{}, err
		}
		var ch port.Changes
		rec, ok := passes.Load(g.Name, s.ID)
		switch {
		case !ok:
			ch.Unknown = "no passing run of " + s.ID + " is recorded on this machine"
		case rec.Key != lp.keys[s.ID]:
			ch.Unknown = "the definition of " + s.ID + ", the environment or the go toolchain changed since its last pass"
		default:
			ch.Files = changedSince(rec.Files, lp.files)
			if len(ch.Files) == 0 {
				if why := replayFails(ctx, env, s, rec.Replay); why != "" {
					ch.Unknown = "nothing changed since the last pass of " + s.ID + ", but go test's cache cannot be shown to replay it (" + why + "), so go test decides what runs again"
				}
			} else if why := readsChanged(env, g, s, rec); why != "" {
				ch.Unknown = why
			}
			for _, f := range ch.Files {
				changed[f] = true
			}
		}
		d, _, err := affect.Decide(port.Gate{Name: g.Name, Always: g.Always, Steps: []port.Step{s}}, ch, ask)
		if err != nil {
			return selected{}, err
		}
		if ok && rec.Key == lp.keys[s.ID] && len(d) == 1 && d[0].Decision == schema.DecisionNarrowed {
			note, tests := impactOf(ctx, env, s, rec, ch.Files, d[0].Units)
			if note != "" {
				d[0].Rule = appendNote(d[0].Rule, note)
			}
			if len(tests) > 0 {
				pending[s.ID] = tests
			}
		}
		decisions = append(decisions, d...)
	}
	if invalid != nil {
		return selected{}, invalid
	}
	affect.Trust(decisions, shadow.Streaks(entries, g.Name), g.Trust, false)
	if !slices.ContainsFunc(decisions, func(d schema.StepSelection) bool {
		return d.Decision == schema.DecisionNarrowed || d.Decision == schema.DecisionUnaffected
	}) {
		var whole []filterLine
		for i, d := range decisions {
			if lastPassTask(g.Steps[i]) {
				whole = append(whole, filterLine{id: d.ID, text: d.Rule})
			}
		}
		return selected{gate: g, whole: whole}, nil
	}
	affect.Needs(g, decisions)
	out, skipped, only := affect.Apply(g, decisions)
	onlyTests := map[string]map[string][]string{}
	for id := range only {
		if tests := pending[id]; len(tests) > 0 {
			onlyTests[id] = tests
		}
	}
	if len(onlyTests) == 0 {
		onlyTests = nil
	}
	files := slices.Sorted(maps.Keys(changed))
	return selected{
		gate: out, skipped: skipped, only: only, onlyTests: onlyTests, changed: files,
		selection: &schema.Selection{Since: schema.LastPass, Changed: len(files), ChangedHash: affect.Hash(files), Trust: g.Trust, Steps: decisions},
	}, nil
}

func (lp *lastPass) record(ctx context.Context, env Env, r schema.Report, runDir string, live io.Writer) {
	if lp == nil {
		return
	}
	defer func() {
		for id := range lp.keys {
			dropCapture(runDir, id)
		}
	}()
	if r.Git == nil || r.Git.Tree != lp.git.Tree || r.Git.EndTree != r.Git.Tree {
		return
	}
	passes := env.passes()
	for _, id := range slices.Sorted(maps.Keys(lp.keys)) {
		if !passedWhole(r.Steps, id) {
			continue
		}
		rec := schema.Pass{Gate: lp.gate, Step: id, Run: r.Name, Tree: lp.git.Tree, Key: lp.keys[id], Files: lp.files,
			Replay: proveReplay(ctx, env, lp, lp.steps[id], runDir), Env: lp.inherited[id]}
		rec.Reads, rec.Blind = proveReads(ctx, env, lp.steps[id], runDir)
		if err := passes.Save(rec); err != nil {
			fmt.Fprintf(live, "warning: %v; its next run takes every package\n", err)
			continue
		}
		if env.Learn != nil {
			env.Learn(ctx, env.Dir, lp.gate, id)
		}
	}
}

func passedWhole(steps []schema.StepRun, id string) bool {
	seen := false
	for _, s := range steps {
		if s.ID != id && s.SplitOf != id && !strings.HasPrefix(s.ID, id+"#") {
			continue
		}
		if s.Status != schema.StatusPassed {
			return false
		}
		seen = true
	}
	return seen
}
