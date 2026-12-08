package app

import (
	"context"
	"testing"
)

func TestAPanickingInterfaceCancelsTheRunAndWaitsForItBeforePanicking(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan terminalRun, 1)
	finished := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(finished)
		done <- terminalRun{}
	}()
	_, uiPanic, uiErr := awaitRun(func() error { panic("interface broke") }, cancel, done)
	if uiPanic != "interface broke" || uiErr != nil {
		t.Fatalf("panic %v error %v, want the interface's panic", uiPanic, uiErr)
	}
	select {
	case <-finished:
	default:
		t.Fatal("awaitRun returned before the cancelled run finished, so its child processes could outlive shinsoku")
	}
}
