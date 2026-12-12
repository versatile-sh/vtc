package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

const warmTTL = 10 * time.Second

type warmingKey struct{}

type takingKey struct{}

func taking(ctx context.Context) context.Context {
	return context.WithValue(ctx, takingKey{}, true)
}

type listFlight struct {
	done chan struct{}
	out  []byte
	err  error
	at   time.Time
}

type listWarm struct {
	mu      sync.Mutex
	flights map[string]*listFlight
}

func newListWarm() *listWarm { return &listWarm{flights: map[string]*listFlight{}} }

func warming(ctx context.Context) context.Context {
	return context.WithValue(ctx, warmingKey{}, true)
}

func (c goCLI) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func warmKeyOf(c goCLI, dir string, args []string) string {
	sum := sha256.New()
	fmt.Fprintf(sum, "dir %q\nargs %q\nenv %q\n", dir, args, c.cli.Environ)
	return hex.EncodeToString(sum.Sum(nil))
}

func (c goCLI) envCached(dir string) bool {
	env := Env{Dir: dir, Environ: c.cli.Environ, Cache: c.cache}
	key, cacheable := goEnvKey(env, nil)
	if !cacheable {
		return false
	}
	_, ok := readGoEnvCache(env, key)
	return ok
}

func (c goCLI) warmList(ctx context.Context, dir string, args []string) ([]byte, error) {
	w, key := c.warm, warmKeyOf(c, dir, args)
	if ctx.Value(warmingKey{}) != nil {
		w.mu.Lock()
		if _, taken := w.flights[key]; taken {
			w.mu.Unlock()
			return nil, nil
		}
		f := &listFlight{done: make(chan struct{})}
		w.flights[key] = f
		w.mu.Unlock()
		if c.envCached(dir) {
			f.out, f.err = c.list(ctx, dir, "go", args)
		} else {
			f.out, f.err = c.cli.Run(ctx, dir, "go", args...)
		}
		f.at = c.clock()
		close(f.done)
		return f.out, f.err
	}
	if ctx.Value(takingKey{}) == nil {
		return c.list(ctx, dir, "go", args)
	}
	w.mu.Lock()
	f := w.flights[key]
	delete(w.flights, key)
	w.mu.Unlock()
	if f != nil {
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if f.err == nil && c.clock().Sub(f.at) < warmTTL {
			return f.out, nil
		}
	}
	return c.list(ctx, dir, "go", args)
}
