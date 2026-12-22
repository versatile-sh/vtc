package app

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/port"
)

const (
	specCloseTime = 3 * time.Second
	parentPoll    = 100 * time.Millisecond
)

var inBackground = signal.Ignored(os.Interrupt)

type specTimeoutError time.Duration

func (t specTimeoutError) Error() string {
	return "the step has a timeout of " + time.Duration(t).String()
}

func unended(ctx context.Context, specs []string) *spec.NotRun {
	if late := new(specTimeoutError); errors.As(context.Cause(ctx), late) {
		return spec.OutOfTime(time.Duration(*late), specs)
	}
	return spec.Cancelled(specs)
}

func whileParentLives(ctx context.Context, env Env) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	if inBackground || runtime.GOOS == "windows" || !inCI(env, port.Step{}) {
		return ctx, cancel
	}
	parent := os.Getppid()
	go func() {
		defer cancel()
		tick := time.NewTicker(parentPoll)
		defer tick.Stop()
		for os.Getppid() == parent {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return ctx, cancel
}

func lastCall(ctx context.Context) (context.Context, context.CancelFunc) {
	last, end := context.WithCancel(context.WithoutCancel(ctx))
	disarm := context.AfterFunc(ctx, func() {
		defer end()
		again := make(chan os.Signal, 1)
		signal.Notify(again, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(again)
		select {
		case <-again:
		case <-time.After(specCloseTime):
		case <-last.Done():
		}
	})
	return last, func() {
		disarm()
		end()
	}
}
