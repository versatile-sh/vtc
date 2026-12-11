//go:build !unix

package playwright

// WithLock runs fn without a lock here: shards that clash on a port fall back to ExecuteWaiting.
func WithLock(_ string, fn func() error) error { return fn() }
