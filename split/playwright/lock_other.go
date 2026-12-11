//go:build !unix

package playwright

import "context"

// WithLock runs fn without a lock on this system: shards that clash on a port fall back to ExecuteWaiting, which waits up to two minutes.
func WithLock(_ context.Context, _ string, fn func() error) error { return fn() }
