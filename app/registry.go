package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/versatile-sh/gate-engine/exec/local"
	"github.com/versatile-sh/gate-engine/gitrepo"
	"github.com/versatile-sh/gate-engine/port"
	jsonreport "github.com/versatile-sh/gate-engine/report/json"
	textreport "github.com/versatile-sh/gate-engine/report/text"
	"github.com/versatile-sh/gate-engine/source/mise"
	"github.com/versatile-sh/gate-engine/store/fs"
)

// Registry holds the adapters by name: a new step source, executor or reporter is one entry here.
type Registry struct {
	Sources   map[string]port.StepSource
	Executors map[string]port.Executor
	Reporters map[string]port.Reporter
	Repo      port.Repo
}

// DefaultRegistry wires the adapters this build ships; environ is what every step inherits.
func DefaultRegistry(environ []string) Registry {
	return Registry{
		Sources:   map[string]port.StepSource{"mise": mise.Source{}},
		Executors: map[string]port.Executor{"local": local.Executor{Environ: environ}},
		Reporters: map[string]port.Reporter{"text": textreport.Reporter{Tail: fs.Tail, Lines: 20}, "json": jsonreport.Reporter{}},
		Repo:      gitrepo.Repo{},
	}
}

func (r Registry) source(spec string) (port.StepSource, string, error) {
	name, arg, ok := strings.Cut(spec, ":")
	if !ok || arg == "" {
		return nil, "", badUsage(fmt.Sprintf("--from %q: expected <source>:<arg>, for example mise:check", spec))
	}
	s, found := r.Sources[name]
	if !found {
		return nil, "", badUsage(fmt.Sprintf("--from %q: unknown source %q, known: %s", spec, name, strings.Join(slices.Sorted(maps.Keys(r.Sources)), ", ")))
	}
	return s, arg, nil
}

func (r Registry) reporter(asJSON bool) port.Reporter {
	if asJSON {
		return r.Reporters["json"]
	}
	return r.Reporters["text"]
}
