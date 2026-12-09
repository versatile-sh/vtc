package app

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/versatile-sh/shinsoku/core/sched"
	"github.com/versatile-sh/shinsoku/core/tui"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/tui/term"
)

func (env Env) lookup(key string) (string, bool) {
	for i := len(env.Environ) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env.Environ[i], "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func useColor(env Env) bool {
	noColor, _ := env.lookup("NO_COLOR")
	on, _ := term.Color("auto", noColor != "", env.Terminal != nil)
	return on
}

func chooseUI(env Env, o runOptions, stderr io.Writer) string {
	termName, _ := env.lookup("TERM")
	_, ci := env.lookup("CI")
	ui, notice, err := term.Choose(term.Request{UI: o.ui, StdinTTY: env.Terminal != nil, StdoutTTY: env.Terminal != nil, Term: termName, CI: ci, JSON: o.asJSON})
	if err != nil {
		return term.UIStream
	}
	if notice != "" {
		fmt.Fprintln(stderr, notice)
	}
	return ui
}

func (l *lockedWriter) swap(w io.Writer) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.w = w
}

type terminalRun struct {
	res      sched.Result
	panicked any
}

func runInTerminal(ctx context.Context, env Env, s sched.Scheduler, g port.Gate, opts sched.Options, live *lockedWriter, after io.Writer, cfg term.Config) sched.Result {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	uiCtx, stopUI := context.WithCancel(ctx)
	defer stopUI()
	ticker := time.NewTicker(time.Second / term.MaxFrameRate)
	defer ticker.Stop()
	cfg.In, cfg.Out, cfg.Console = env.Terminal, after, term.TTY{Fd: env.Terminal.Fd()}
	cfg.Now, cfg.Tick, cfg.Resize, cfg.Cancel, cfg.Jobs = env.Now, ticker.C, term.NotifyResize(runCtx), cancel, opts.Jobs
	for _, step := range g.Steps {
		cfg.Steps = append(cfg.Steps, tui.Planned{ID: step.ID, Split: step.Split != nil, Est: step.Estimate})
	}
	prog := term.New(cfg)
	live.swap(prog)
	s.Observer, s.Split = prog, prog.Splitter(s.Split)
	done := make(chan terminalRun, 1)
	go func() {
		var out terminalRun
		defer func() {
			if r := recover(); r != nil {
				out.panicked = r
				stopUI()
			}
			done <- out
		}()
		out.res = s.Execute(runCtx, g, opts)
		cpu, peak := totals(out.res.Steps)
		prog.Ended(out.res.Status, out.res.Wall, cpu, peak)
	}()
	out, uiPanic, uiErr := awaitRun(func() error { return prog.Run(uiCtx) }, cancel, done)
	live.swap(after)
	if uiPanic != nil {
		panic(uiPanic)
	}
	if out.panicked != nil {
		panic(out.panicked)
	}
	_ = prog.Replay(after)
	if uiErr != nil {
		fmt.Fprintf(after, "shinsoku: the interactive interface stopped: %v; the run was cancelled\n", uiErr)
	}
	return out.res
}

func awaitRun(ui func() error, cancel context.CancelFunc, done <-chan terminalRun) (terminalRun, any, error) {
	uiPanic, uiErr := func() (p any, err error) {
		defer func() {
			p = recover()
		}()
		return nil, ui()
	}()
	if uiPanic != nil || uiErr != nil {
		cancel()
	}
	return <-done, uiPanic, uiErr
}

func totals(steps []schema.StepRun) (time.Duration, int64) {
	var cpu time.Duration
	var peak int64
	for _, s := range steps {
		cpu += time.Duration(s.UserCPUMS+s.SystemCPUMS) * time.Millisecond
		peak = max(peak, s.PeakRSSKiB)
	}
	return cpu, peak
}
