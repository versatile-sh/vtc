package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/versatile-sh/shinsoku/core/cache"
	"github.com/versatile-sh/shinsoku/fingerprint"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/gotest"
)

const gotestName = "gotest"

type keyer struct {
	env   Env
	mu    sync.Mutex
	tools map[string]cache.Tool
}

func usesGotest(s port.Step) bool {
	return (s.Split != nil && s.Split.By == gotestName) || (s.Select != nil && s.Select.By == gotestName)
}

func gotestOptions(s port.Step) ([]string, string) {
	patterns := []string{"./..."}
	if s.Split != nil && s.Split.By == gotestName {
		if p := s.Split.Options["packages"]; len(p) > 0 {
			patterns = p
		}
		return patterns, strings.Join(s.Split.Options["flags"], " ")
	}
	if p := s.Select.Options["packages"]; len(p) > 0 {
		patterns = p
	}
	return patterns, strings.Join(s.Select.Options["flags"], " ")
}

func (k *keyer) runner(env map[string]string) gotest.Runner {
	r := k.env.Registry.Commands
	if e, ok := r.(envRunner); ok && len(env) > 0 {
		return e.WithEnv(env)
	}
	return r
}

type envRunner interface {
	WithEnv(env map[string]string) gotest.Runner
}

func (k *keyer) tool(ctx context.Context, def port.Step, command string) (cache.Tool, error) {
	id := strings.Join([]string{command, def.Dir, fingerprint.Definition(port.Step{Env: def.Env})}, "\x01")
	k.mu.Lock()
	t, ok := k.tools[id]
	k.mu.Unlock()
	if ok {
		return t, nil
	}
	out, err := k.runner(def.Env).Run(ctx, filepath.Join(k.env.Dir, def.Dir), "sh", "-c", command)
	if err != nil {
		return cache.Tool{}, fmt.Errorf("tool %q: %w", command, err)
	}
	t = cache.Tool{Command: command, Digest: cache.Digest(out)}
	k.mu.Lock()
	k.tools[id] = t
	k.mu.Unlock()
	return t, nil
}
