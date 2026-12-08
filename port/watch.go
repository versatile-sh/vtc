package port

import "context"

// Watcher reports changed files under its root until ctx ends: each call of emit is one batch of paths, relative to the
// root and slash-separated, in any order; it returns nil when ctx ends, an error when it cannot watch.
type Watcher interface {
	Watch(ctx context.Context, emit func(paths []string)) error
}
