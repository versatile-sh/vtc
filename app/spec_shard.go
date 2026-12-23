package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const shellSignal = 128

var errSpecCut = errors.New("cut short")

type specLoop struct {
	env      Env
	opts     spec.Options
	dir      string
	index    spec.Index
	progress string
	log      io.Writer
	run      func(ctx context.Context, command string) (failure string, err error)
}

func (l specLoop) all(ctx context.Context, planned []string) spec.Results {
	all, failed := spec.Results{Runner: l.opts.By, Specs: []spec.SpecResult{}}, 0
	for i, path := range planned {
		if l.opts.MaxFailures > 0 && failed >= l.opts.MaxFailures {
			all.NotRun = spec.StoppedAfter(failed, planned[i:])
			break
		}
		if ctx.Err() != nil {
			all.NotRun = unended(ctx, planned[i:])
			break
		}
		fmt.Fprintf(l.log, "vtc: spec %d of %d: %s\n", i+1, len(planned), path)
		l.tell(spec.ProgressRunning(l.env.Now(), path))
		got, err := l.one(ctx, path)
		if errors.Is(err, errSpecCut) {
			all.NotRun = unended(ctx, planned[i:])
			break
		}
		if err != nil {
			all.Problems = append(all.Problems, spec.Broken(l.opts.By, err).Problems...)
			break
		}
		for _, s := range got.Specs {
			l.tell(s.Progress(l.env.Now()))
		}
		if got.Failed() {
			failed++
		}
		all.Specs, all.Problems = append(all.Specs, got.Specs...), append(all.Problems, got.Problems...)
	}
	return all
}

func (l specLoop) tell(line spec.ProgressLine) {
	if l.progress == "" {
		return
	}
	if err := spec.Tell(l.progress, line); err != nil {
		fmt.Fprintf(l.log, "vtc: %v\n", err)
	}
}

func (l specLoop) one(ctx context.Context, path string) (spec.Results, error) {
	results, err := os.MkdirTemp(tempOf(l.env.Environ), "vtc-spec-")
	if err != nil {
		return spec.Results{}, onDisk(err)
	}
	defer func() { _ = os.RemoveAll(results) }()
	start := l.env.Now().UTC()
	failure, err := l.run(ctx, l.opts.SpecCommand(results, path))
	end := l.env.Now().UTC()
	if err != nil {
		return spec.Results{}, fmt.Errorf("run the command of %s: %w", path, err)
	}
	got, err := l.opts.CollectOne(l.dir, results, path, failure, l.index)
	for i := range got.Specs {
		took := end.Sub(start).Milliseconds()
		got.Specs[i].MS, got.Specs[i].StartedAt, got.Specs[i].EndedAt = &took, &start, &end
	}
	return got, err
}

func specShell(env Env, log io.Writer) func(context.Context, string) (string, error) {
	return func(ctx context.Context, command string) (string, error) {
		cmd := exec.CommandContext(ctx, "sh")
		cmd.Args = append(cmd.Args, "-c", command)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = env.Dir, env.Environ, log, log
		err := trace.Run(ctx, cmd)
		exit := new(exec.ExitError)
		switch {
		case ctx.Err() != nil:
			return "", errSpecCut
		case errors.As(err, &exit):
			return exit.String(), nil
		case err != nil:
			return "", fmt.Errorf("%w (fix: install sh)", err)
		}
		return "", nil
	}
}

type shardEnd struct {
	ran  spec.Results
	code int
	cut  bool
	busy time.Duration
}

type shardRun struct {
	env    Env
	target specTarget
	ex     port.Executor
	listed []string
	dir    string
	log    io.Writer
	kill   <-chan struct{}
	apart  map[string]string
}

func runSpecShard(ctx context.Context, env Env, t specTarget, listed, left []string, dir string) (shardEnd, error) {
	none := spec.Results{Runner: t.opts.By, Specs: []spec.SpecResult{}}
	if len(left) == 0 {
		return shardEnd{ran: none}, nil
	}
	ex, ok := env.Registry.Executors["local"]
	if !ok {
		return shardEnd{}, errors.New("no local executor in this build (fix: use a released vtc)")
	}
	log, err := openLog(filepath.Join(dir, specLogFile))
	if err != nil {
		return shardEnd{}, onDisk(err)
	}
	defer log.Close()
	if t.step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, t.step.Timeout, specTimeoutError(t.step.Timeout))
		defer cancel()
	}
	last, end := lastCall(ctx)
	defer end()
	r := shardRun{env: env, target: t, ex: ex, listed: listed, dir: dir, log: log, kill: last.Done()}
	start := env.Now()
	var out shardEnd
	switch {
	case ctx.Err() != nil:
		none.NotRun = unended(ctx, left)
		out = shardEnd{ran: none, cut: true}
	case t.opts.Process == spec.ProcessSpec:
		loop := specLoop{env: env, opts: t.opts, dir: t.dir, index: t.opts.Index(listed), progress: r.file(specProgress), log: log, run: r.one}
		out.ran = loop.all(ctx, left)
		out.cut = ctx.Err() != nil && out.ran.NotRun != nil
	default:
		out = r.whole(ctx, left)
	}
	if out.cut {
		out.busy = sinceLastEnd(env.Now(), start, out.ran.Specs)
	}
	noteSpecs(out.ran, log)
	return out, nil
}

func sinceLastEnd(now, start time.Time, ran []spec.SpecResult) time.Duration {
	for _, s := range ran {
		if s.EndedAt != nil && s.EndedAt.After(start) {
			start = *s.EndedAt
		}
	}
	return now.Sub(start)
}

func noteSpecs(got spec.Results, log io.Writer) {
	for _, p := range got.Problems {
		fmt.Fprintf(log, "vtc: %s\n", p)
	}
	if got.NotRun != nil {
		fmt.Fprintf(log, "vtc: the shard %s\n", got.NotRun)
	}
}

func (r shardRun) file(name string) string { return filepath.Join(r.dir, name) }

func (r shardRun) variable(name string) string {
	value, _ := lookupEnv(r.env.Environ, name)
	if own, ok := r.target.step.Env[name]; ok {
		value = own
	}
	return value
}

func (r shardRun) execute(ctx context.Context, command string) (out port.Outcome, cut bool) {
	step := r.target.step
	step.Run, step.Timeout, step.Env = []string{command}, 0, maps.Clone(step.Env)
	if step.Env == nil {
		step.Env = map[string]string{}
	}
	step.Env[spec.ProgressEnv] = r.file(specProgress)
	maps.Copy(step.Env, r.apart)
	out = r.ex.Execute(ctx, port.Invocation{Step: step, Dir: r.target.dir, Log: r.file(specLogFile), Results: r.file(specResultsFile),
		InheritTmp: true, AsWritten: true, Beside: true, Gentle: true, Kill: r.kill})
	return out, out.Status == schema.StatusCancelled || out.Status == schema.StatusTimedOut
}

func (r shardRun) one(ctx context.Context, command string) (failure string, err error) {
	switch out, cut := r.execute(ctx, command); {
	case cut:
		return "", errSpecCut
	case out.Status == schema.StatusPassed:
		return "", nil
	case out.Signal != 0:
		return "signal: " + syscall.Signal(out.Signal).String(), nil
	case out.ExitCode == schema.NoExit:
		return "", errors.New(out.Reason + " (fix: install sh)")
	default:
		return fmt.Sprintf("exit status %d", out.ExitCode), nil
	}
}

func (r shardRun) whole(ctx context.Context, specs []string) shardEnd {
	broken := func(err error) shardEnd { return shardEnd{ran: spec.Broken(r.target.opts.By, err)} }
	results, err := os.MkdirTemp(tempOf(r.env.Environ), "vtc-shard-")
	if err != nil {
		return broken(onDisk(err))
	}
	defer func() { _ = os.RemoveAll(results) }()
	command, err := r.command(results, specs)
	if err == nil && r.target.atOnce > 1 {
		r.apart, err = spec.CypressApart(results, r.variable)
	}
	if err != nil {
		return broken(onDisk(err))
	}
	soft, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	disarm := context.AfterFunc(ctx, func() {
		if err := r.target.opts.Cancel(results); err != nil {
			fmt.Fprintf(r.log, "vtc: a spec that is running may be told as failed: %v\n", err)
		}
		stop()
	})
	defer disarm()
	out, cut := r.execute(soft, command)
	end := shardEnd{code: exitOf(out), cut: cut}
	if cut {
		end.ran, err = r.target.opts.Interrupted(r.target.dir, results, r.dir, unended(ctx, specs))
	} else {
		end.ran, err = r.target.opts.Collect(r.target.dir, results, r.dir, specs, r.listed)
	}
	if err != nil {
		return broken(err)
	}
	return end
}

func (r shardRun) command(results string, specs []string) (string, error) {
	command, err := r.target.opts.StartCommand(results, specs)
	if err != nil || len(command) <= scriptLimit {
		return command, err
	}
	script := r.file(specScriptFile)
	return "sh " + spec.Quote(script), pwWrite(script, []byte(command+"\n"))
}

func exitOf(out port.Outcome) int {
	switch {
	case out.Status == schema.StatusPassed || out.Status == schema.StatusCancelled || out.Status == schema.StatusTimedOut:
		return ExitOK
	case out.Signal != 0:
		return shellSignal + out.Signal
	case out.ExitCode == ExitOK:
		return ExitFail
	default:
		return out.ExitCode
	}
}
