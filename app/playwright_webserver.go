package app

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/playwright"
	playwrightsplit "github.com/versatile-sh/shinsoku/splitter/playwright"
)

const webServerLock = "playwright-webserver"

func withWebServerLocks(env Env, g port.Gate, warn io.Writer) port.Gate {
	steps := slices.Clone(g.Steps)
	for i, s := range steps {
		if s.Split == nil || s.Split.By != playwrightsplit.Name || slices.Contains(s.Locks, webServerLock) {
			continue
		}
		fixed, ok := playwright.FindFixedPortServer(filepath.Join(env.Dir, s.Dir))
		if !ok {
			continue
		}
		steps[i].Locks = append(slices.Clone(s.Locks), webServerLock)
		if warn != nil {
			fmt.Fprintf(warn, "webserver %s:%d pins a port without reusing a server, so the shards of %s run one at a time; set reuseExistingServer or a port per shard to run them together\n", fixed.File, fixed.Line, s.ID)
		}
	}
	g.Steps = steps
	return g
}
