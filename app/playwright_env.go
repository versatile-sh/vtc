package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func keepTransforms(step port.Step, environ []string) port.Step {
	if !runsPlaywright(step) {
		return step
	}
	env := maps.Clone(step.Env)
	if env == nil {
		env = map[string]string{}
	}
	lookup := func(k string) bool {
		_, set := env[k]
		_, inherited := lookupEnv(environ, k)
		return set || inherited
	}
	for k, v := range playwright.TransformEnv(tempOf(environ), lookup) {
		env[k] = v
	}
	step.Env = env
	return step
}

type unsplitter interface {
	Unsplit(ctx context.Context, req port.SplitRequest) (port.SplitPlan, error)
}

func (r *stepRunner) unsplit(ctx context.Context, sp port.Splitter, req port.SplitRequest) error {
	u, ok := sp.(unsplitter)
	if !ok {
		return nil
	}
	p, err := u.Unsplit(ctx, req)
	if _, follow := onlyMarked(r.env, req.Step, nil, p, err, r.live); err != nil && !follow {
		return err
	}
	if p.Note != "" {
		fmt.Fprintf(r.live, "reports  %s  %s\n", req.Step.ID, p.Note)
	}
	r.prepare(req.Step.ID, p)
	return nil
}

func (r *stepRunner) prepare(id string, p port.SplitPlan) {
	for _, left := range p.Clear {
		if err := os.RemoveAll(left); err != nil {
			fmt.Fprintf(r.live, "vtc: clear %s: %v\n", left, err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copyTo[id] = p.Results
}

func (r *stepRunner) mergeReports(ctx context.Context, step port.Step, g *splitGroup, shards []schema.StepRun) {
	if g.merge.Config == "" || ctx.Err() != nil {
		return
	}
	blobs := map[string]string{}
	for _, s := range shards {
		blob := r.results(s.ID) + playwright.BlobSuffix
		r.mu.Lock()
		got, read := g.results[s.ID]
		r.mu.Unlock()
		if _, err := os.Stat(blob); err == nil {
			blobs[s.ID] = blob
		} else if !read || len(got.Tests) > 0 {
			fmt.Fprintf(r.live, "reports  %s  the reports of the config are not written: %s left none to join\n", step.ID, s.ID)
			return
		}
	}
	if len(blobs) == 0 {
		return
	}
	environ := slices.Clone(r.env.Environ)
	for _, k := range slices.Sorted(maps.Keys(step.Env)) {
		environ = append(environ, k+"="+step.Env[k])
	}
	var out bytes.Buffer
	log := r.log(step.ID + "#reports")
	err := playwright.MergeReports(ctx, filepath.Join(g.req.Root, step.Dir), environ, g.merge.Config, filepath.Join(r.dir.Path, "steps", step.ID+".reports"), blobs, g.merge.Files, &out)
	for _, blob := range blobs {
		_ = os.Remove(blob)
	}
	if werr := pwWrite(log, out.Bytes()); err == nil {
		err = werr
	}
	if err != nil {
		for _, f := range g.merge.Files {
			_ = os.Remove(f)
		}
		fmt.Fprintf(r.live, "reports  %s  the reports of the config are not written: %v  log %s\n", step.ID, err, log)
		return
	}
	var written []string
	for _, f := range g.merge.Files {
		if _, err := os.Stat(f); err == nil {
			written = append(written, shownPath(r.env, f))
		}
	}
	if len(written) > 0 {
		fmt.Fprintf(r.live, "reports  %s  %s, from %s\n", step.ID, strings.Join(written, ", "), plural(len(blobs), "shard"))
	}
}

func (r *stepRunner) copyResults(id, from string) {
	r.mu.Lock()
	to := r.copyTo[id]
	r.mu.Unlock()
	if to == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Clean(from))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = pwWrite(to, raw)
	}
	if err != nil {
		fmt.Fprintf(r.live, "vtc: copy the results of %s to %s: %v\n", id, to, err)
	}
}

func onlyMarked(env Env, step port.Step, whole []string, p port.SplitPlan, err error, live io.Writer) (port.SplitPlan, bool) {
	var f *playwright.FocusError
	if !env.marks || !errors.As(err, &f) || inCI(env, step) {
		return port.SplitPlan{}, false
	}
	fmt.Fprintf(live, "only     %s  test.only at %s leaves out %d of %d tests, as in npx playwright test\n", step.ID, f.Where(), f.Left, f.Of)
	note := "unsplit, for test.only"
	if p.Note != "" {
		note = appendNote(note, p.Note)
	}
	return port.SplitPlan{Shards: []port.Shard{{Run: whole}}, Whole: true, Note: note, Clear: p.Clear, Results: p.Results}, true
}

func inCI(env Env, step port.Step) bool {
	v, set := step.Env["CI"]
	if !set {
		v, _ = env.lookup("CI")
	}
	return v != "" && v != "0" && v != "false"
}

type keeper interface {
	Keeps(ctx context.Context, req port.SplitRequest) error
}

func keeps(ctx context.Context, sp port.Splitter, req port.SplitRequest) bool {
	k, ok := sp.(keeper)
	return !ok || k.Keeps(ctx, req) == nil
}

func keepReporters(step port.Step, env Env, split bool) port.Step {
	if step.Splitter != playwrightsplit.Name {
		return step
	}
	if version, ok := playwright.InstalledVersion(filepath.Join(env.Dir, step.Dir)); !ok || !playwright.KeepsReporters(version) {
		return step
	}
	step.Run = slices.Clone(step.Run)
	for i, command := range step.Run {
		step.Run[i] = playwright.AddReportersInShell(command, split)
	}
	return step
}

func runsPlaywright(step port.Step) bool {
	return step.Splitter == playwrightsplit.Name || slices.ContainsFunc(step.Run, func(c string) bool { return strings.Contains(c, "playwright test") })
}
