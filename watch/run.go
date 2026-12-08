package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/versatile-sh/shinsoku/core/watchloop"
	"github.com/versatile-sh/shinsoku/port"
)

// Session is one watch session: the watcher, how to read the config, how to run one task, and the clock.
// Run must return once its ctx is cancelled and everything it started has ended; After is time.After in production.
type Session struct {
	Watcher port.Watcher
	Load    func(ctx context.Context) (watchloop.Config, error)
	Run     func(ctx context.Context, task string) error
	Now     port.Clock
	After   func(d time.Duration) <-chan time.Time
	Out     io.Writer
}

type finished struct {
	task string
	run  int
	err  error
}

// Watch runs the session until ctx ends or the watcher fails; it returns only after every task run has returned.
func (s Session) Watch(ctx context.Context) error {
	if s.Watcher == nil || s.Load == nil || s.Run == nil || s.Now == nil || s.After == nil || s.Out == nil {
		return errors.New("watch: session is missing a watcher, a loader, a runner, a clock or an output")
	}
	cfg, err := s.Load(ctx)
	if err != nil {
		return err
	}
	loop, err := watchloop.New(cfg)
	if err != nil {
		return err
	}
	wctx, stopWatcher := context.WithCancel(context.WithoutCancel(ctx))
	events := make(chan watchloop.Event)
	watchErr := make(chan error, 1)
	var bg sync.WaitGroup
	bg.Go(func() {
		watchErr <- s.Watcher.Watch(wctx, func(paths []string) {
			select {
			case events <- watchloop.Changed{Paths: paths, At: s.Now()}:
			case <-wctx.Done():
			}
		})
	})
	defer func() {
		stopWatcher()
		bg.Wait()
	}()
	d := &driver{s: s, loop: loop, bg: &bg, events: events, done: make(chan finished), cancels: map[int]context.CancelFunc{}}
	return d.serve(ctx, wctx, watchErr)
}

type driver struct {
	s       Session
	loop    *watchloop.Loop
	bg      *sync.WaitGroup
	events  chan watchloop.Event
	done    chan finished
	cancels map[int]context.CancelFunc
	failure error
}

func (d *driver) serve(ctx, wctx context.Context, watchErr <-chan error) error {
	interrupted := ctx.Done()
	if d.apply(wctx, d.loop.Begin()) {
		return d.failure
	}
	for {
		var actions []watchloop.Action
		select {
		case <-interrupted:
			interrupted = nil
			actions = d.loop.Handle(watchloop.Interrupt{})
		case err := <-watchErr:
			watchErr = nil
			if err != nil {
				d.failure = fmt.Errorf("watch: %w", err)
				fmt.Fprintln(d.s.Out, "watch stopped:", err)
				actions = d.loop.Handle(watchloop.Interrupt{})
			}
		case e := <-d.events:
			actions = d.loop.Handle(e)
		case f := <-d.done:
			d.report(f)
			delete(d.cancels, f.run)
			actions = d.loop.Handle(watchloop.Finished{Task: f.task, Run: f.run})
		}
		if d.apply(wctx, actions) {
			return d.failure
		}
	}
}

func (d *driver) report(f finished) {
	switch {
	case f.err == nil:
		fmt.Fprintf(d.s.Out, "ok       %s\n", f.task)
	case errors.Is(f.err, context.Canceled):
		fmt.Fprintf(d.s.Out, "stopped  %s\n", f.task)
	default:
		fmt.Fprintf(d.s.Out, "FAIL     %s  %v\n", f.task, f.err)
	}
}

func (d *driver) apply(ctx context.Context, actions []watchloop.Action) bool {
	for _, a := range actions {
		switch a := a.(type) {
		case watchloop.Start:
			fmt.Fprintf(d.s.Out, "start    %s  (%s)\n", a.Task, a.Reason)
			rctx, cancel := context.WithCancel(ctx)
			d.cancels[a.Run] = cancel
			d.bg.Go(func() {
				err := d.s.Run(rctx, a.Task)
				if rctx.Err() != nil && err != nil {
					err = context.Canceled
				}
				d.done <- finished{task: a.Task, run: a.Run, err: err}
			})
		case watchloop.Cancel:
			if cancel := d.cancels[a.Run]; cancel != nil {
				cancel()
			}
		case watchloop.Wake:
			d.bg.Go(func() {
				select {
				case <-d.s.After(a.At.Sub(d.s.Now())):
				case <-ctx.Done():
					return
				}
				select {
				case d.events <- watchloop.Tick(a):
				case <-ctx.Done():
				}
			})
		case watchloop.Reload:
			d.bg.Go(func() {
				cfg, err := d.s.Load(ctx)
				select {
				case d.events <- watchloop.Reloaded{Config: cfg, Err: err}:
				case <-ctx.Done():
				}
			})
		case watchloop.Note:
			fmt.Fprintln(d.s.Out, a.Text)
		case watchloop.Stop:
			return true
		}
	}
	return false
}
