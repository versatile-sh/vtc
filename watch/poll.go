// Package watch runs a watch session: a polling port.Watcher over the standard library, and the driver that feeds a
// watchloop.Loop and runs its actions.
package watch

import (
	"context"
	"errors"
	iofs "io/fs"
	"os"
	"slices"
	"time"
)

// DefaultInterval is how often Poller walks the tree.
const DefaultInterval = 500 * time.Millisecond

// Ticker returns a channel that ticks every d and a function that stops it; the composition root passes time.NewTicker.
type Ticker func(d time.Duration) (<-chan time.Time, func())

// Poller implements port.Watcher by walking Root on every tick and comparing size, modification time and mode.
// Skip names directories, relative to Root, that the walk never enters; .git is never entered.
type Poller struct {
	Root     string
	Interval time.Duration
	Skip     func(dir string) bool
	Ticker   Ticker
}

type stamp struct {
	size  int64
	mtime time.Time
	mode  iofs.FileMode
}

// Watch walks once for the baseline, then emits the paths created, changed or removed since the previous walk.
func (p Poller) Watch(ctx context.Context, emit func(paths []string)) error {
	if p.Ticker == nil {
		return errors.New("watch: poller has no ticker")
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	prev, err := p.snapshot(root.FS())
	if err != nil {
		return err
	}
	ticks, stop := p.Ticker(p.interval())
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
		}
		next, err := p.snapshot(root.FS())
		if err != nil {
			return err
		}
		if changed := diff(prev, next); len(changed) > 0 {
			emit(changed)
		}
		prev = next
	}
}

func (p Poller) interval() time.Duration {
	if p.Interval > 0 {
		return p.Interval
	}
	return DefaultInterval
}

func (p Poller) snapshot(fsys iofs.FS) (map[string]stamp, error) {
	out := map[string]stamp{}
	err := iofs.WalkDir(fsys, ".", func(path string, d iofs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, iofs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if path != "." && (d.Name() == ".git" || (p.Skip != nil && p.Skip(path))) {
				return iofs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, iofs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		out[path] = stamp{size: info.Size(), mtime: info.ModTime(), mode: info.Mode()}
		return nil
	})
	return out, err
}

func diff(prev, next map[string]stamp) []string {
	var changed []string
	for path, s := range next {
		if old, ok := prev[path]; !ok || old.size != s.size || !old.mtime.Equal(s.mtime) || old.mode != s.mode {
			changed = append(changed, path)
		}
	}
	for path := range prev {
		if _, ok := next[path]; !ok {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	return changed
}
