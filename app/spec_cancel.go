package app

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

const specCloseTime = 3 * time.Second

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
