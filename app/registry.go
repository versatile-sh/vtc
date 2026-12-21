package app

import (
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/config/yamlfile"
	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/internal/gitrepo"
	jsonreport "github.com/versatile-sh/vtc/internal/report/json"
	textreport "github.com/versatile-sh/vtc/internal/report/text"
	gotestselect "github.com/versatile-sh/vtc/internal/selector/gotest"
	playwrightselect "github.com/versatile-sh/vtc/internal/selector/playwright"
	vxcselect "github.com/versatile-sh/vtc/internal/selector/vxc"
	"github.com/versatile-sh/vtc/internal/source/mise"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/spec"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	playwrightsplit "github.com/versatile-sh/vtc/internal/splitter/playwright"
	specsplit "github.com/versatile-sh/vtc/internal/splitter/spec"
	"github.com/versatile-sh/vtc/internal/store/fs"
	"github.com/versatile-sh/vtc/internal/vxengine"
	"github.com/versatile-sh/vtc/port"
)

// Registry holds the adapters by name: a new step source, executor, splitter, selector, reporter or configuration format is one entry here.
// Commands runs the go listings and tool commands an inputs digest reads.
type Registry struct {
	Sources   map[string]port.StepSource
	Executors map[string]port.Executor
	Splitters map[string]port.Splitter
	Selectors map[string]port.Selector
	Reporters map[string]port.Reporter
	Repo      port.Repo
	Formats   []port.ConfigFormat
	Commands  gotest.Runner
	JSImports JSImports
}

// DefaultRegistry wires the adapters this build ships; environ is what every step inherits.
func DefaultRegistry(environ []string) Registry {
	return Registry{
		Sources:   map[string]port.StepSource{"mise": mise.Source{}},
		Executors: map[string]port.Executor{"local": local.Executor{Environ: environ, Inline: inliner(), Faster: engineGoTest(self())}},
		Splitters: map[string]port.Splitter{
			gotestsplit.Name:     gotestsplit.Splitter{Runner: gotestsplit.CLI{Environ: environ}, Self: self(), Vxtest: func() bool { return vxengine.Selected(environ) }},
			playwrightsplit.Name: playwrightsplit.Splitter{Runner: playwright.ExecEnv(environ)},
			spec.Name:            specsplit.Splitter{By: spec.Name, Self: self(), Shell: shellOutput(environ)},
			spec.Cypress:         specsplit.Splitter{By: spec.Cypress, Self: self(), Shell: shellOutput(environ)},
		},
		Selectors: map[string]port.Selector{
			gotestselect.Name:     gotestselect.Selector{Runner: gotestsplit.CLI{Environ: environ}},
			playwrightselect.Name: playwrightselect.Selector{Runner: playwright.ExecEnv(environ), Now: time.Now},
			playwrightselect.CoverageName: playwrightselect.Coverage{
				Selector: playwrightselect.Selector{Runner: playwright.ExecEnv(environ), Now: time.Now}, Repo: gitrepo.Repo{},
			},
		},
		Reporters: map[string]port.Reporter{"text": textreport.Reporter{Tail: fs.Tail, Lines: 20}, "json": jsonreport.Reporter{}},
		Repo:      gitrepo.Repo{},
		Formats:   []port.ConfigFormat{yamlfile.Format{}},
		Commands:  gotestsplit.CLI{Environ: environ},
	}
}

// WithTestLevel makes the vxc engine the default of the gotest selector, plus its test-level narrowing when
// VTC_SELECT_TESTS=vxc; only a registry whose steps inherit the process environment may take it, as vxc reads it.
func (r Registry) WithTestLevel(environ []string) Registry {
	sel, ok := r.Selectors[gotestselect.Name].(gotestselect.Selector)
	if !ok {
		return r
	}
	sel.Engine = vxcselect.PackageEngine{Environ: environ}
	if vxcselect.Enabled(environ) {
		sel.Narrower = vxcselect.Narrower{Environ: environ}
	}
	r.Selectors = maps.Clone(r.Selectors)
	r.Selectors[gotestselect.Name] = sel
	return r
}

func (r Registry) splitter(name string) (port.Splitter, error) {
	s, ok := r.Splitters[name]
	if !ok {
		return nil, badUsage(fmt.Sprintf("unknown splitter %q, known: %s", name, strings.Join(slices.Sorted(maps.Keys(r.Splitters)), ", ")))
	}
	return s, nil
}

func (r Registry) selector(name string) (port.Selector, error) {
	s, ok := r.Selectors[name]
	if !ok {
		return nil, badUsage(fmt.Sprintf("unknown selector %q, known: %s", name, strings.Join(slices.Sorted(maps.Keys(r.Selectors)), ", ")))
	}
	return s, nil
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

func inliner() local.Inliner {
	if exe := self(); exe != "" && runtime.GOOS == "linux" {
		return inlineGoTest(exe)
	}
	return nil
}

func tempOf(environ []string) string {
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		if v, ok := lookupEnv(environ, k); ok && v != "" {
			return v
		}
	}
	return os.TempDir()
}

func self() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}
