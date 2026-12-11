package playwright

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func instant(time.Duration) <-chan time.Time {
	c := make(chan time.Time, 1)
	c <- time.Time{}
	return c
}

func TestExecuteWaiting(t *testing.T) {
	clash := "Error: http://localhost:4000 " + portClashMarker + " or set reuseExistingServer:true"
	t.Run("a port clash is retried until the shard holding the port is gone", func(t *testing.T) {
		calls := 0
		run := func(_ context.Context, _ string, _, _ []string, w io.Writer) (int, error) {
			calls++
			if calls < 3 {
				_, _ = w.Write([]byte(clash))
				return 1, nil
			}
			_, _ = w.Write([]byte("3 passed"))
			return 0, nil
		}
		var log bytes.Buffer
		code, err := executeWaiting(t.Context(), "", nil, nil, &log, run, instant)
		if err != nil || code != 0 || calls != 3 || !strings.HasSuffix(log.String(), "3 passed") || strings.Count(log.String(), "waiting") != 2 {
			t.Fatalf("code=%d err=%v calls=%d log=%q", code, err, calls, log.String())
		}
	})
	t.Run("a failing test is not retried", func(t *testing.T) {
		calls := 0
		run := func(_ context.Context, _ string, _, _ []string, w io.Writer) (int, error) {
			calls++
			_, _ = w.Write([]byte("1 failed"))
			return 1, nil
		}
		var log bytes.Buffer
		code, _ := executeWaiting(t.Context(), "", nil, nil, &log, run, instant)
		if code != 1 || calls != 1 || log.String() != "1 failed" {
			t.Fatalf("code=%d calls=%d log=%q", code, calls, log.String())
		}
	})
	t.Run("a cancelled run stops waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		run := func(_ context.Context, _ string, _, _ []string, w io.Writer) (int, error) {
			_, _ = w.Write([]byte(clash))
			return 1, nil
		}
		_, err := executeWaiting(ctx, "", nil, nil, io.Discard, run, func(time.Duration) <-chan time.Time { return nil })
		if err == nil {
			t.Fatal("want the context error")
		}
	})
}
