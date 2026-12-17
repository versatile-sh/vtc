package app

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	"github.com/versatile-sh/vtc/port"
)

const webServerLock = "playwright-webserver"

func lockWebServer(env Env, s port.Step, warn io.Writer) port.Step {
	if s.Split == nil || s.Split.By != playwrightsplit.Name || slices.Contains(s.Locks, webServerLock) {
		return s
	}
	fixed, ok := playwright.FindServer(filepath.Join(env.Dir, s.Dir))
	if !ok {
		return s
	}
	s.Locks = append(slices.Clone(s.Locks), webServerLock)
	if warn != nil {
		fmt.Fprintf(warn, "webserver %s:%d starts a server on the same port for every shard of %s, so they run one at a time\n", fixed.File, fixed.Line, s.ID)
	}
	return s
}

func withWebServerLocks(env Env, g port.Gate, warn io.Writer) port.Gate {
	g.Steps = slices.Clone(g.Steps)
	for i, s := range g.Steps {
		g.Steps[i] = lockWebServer(env, s, warn)
	}
	return g
}
