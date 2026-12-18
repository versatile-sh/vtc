package playwright

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Listing is every test npx playwright test --list reports, in order, with serial group, version and worker setup.
// Notes say where a group stayed whole; Suite is the Digest before a selection narrows it; Reporters are the config's, Reports their files.
type Listing struct {
	Tests         []Test
	Root          string
	Version       string
	Workers       int
	FullyParallel bool
	Notes         []string
	Origins       []string
	Suite         string
	Reporters     []string
	Reports       []ReportFile
	inputs        []string
	outputs       []string
	reach         reachConfig
	focus         focus
	after         map[string][]string
	stopAfter     int
	unread        bool
}

// Digest returns a hash of the sorted test ids, to freeze a listing in a plan and detect a test added or moved since.
func (l Listing) Digest() string {
	ids := make([]string, len(l.Tests))
	for i, t := range l.Tests {
		ids[i] = t.ID
	}
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\n")))
	return hex.EncodeToString(sum[:])
}

// IDs returns the test ids in listing order.
func (l Listing) IDs() []string {
	ids := make([]string, len(l.Tests))
	for i, t := range l.Tests {
		ids[i] = t.ID
	}
	return ids
}

var refused = []string{"shard", "test-list", "test-list-invert", "reporter", "add-reporter", "list", "repeat-each", "last-failed", "only-changed", "max-failures", "x"}

// CheckArgs refuses the Playwright arguments a shard cannot honour: they select tests, change the reporter or stop a run early.
func CheckArgs(args []string) error {
	for _, a := range args {
		name := strings.TrimLeft(a, "-")
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, _, _ = strings.Cut(name, "=")
		if slices.Contains(refused, name) {
			return fmt.Errorf("%w: argument %s selects tests, changes the reporter or stops early, which a shard cannot honour", ErrInvalidInput, a)
		}
	}
	return nil
}

// Output returns the output folder of the first project relative to dir, with slashes; empty when the listing names none.
func (l Listing) Output(dir string) string {
	if len(l.outputs) == 0 || l.outputs[0] == "" {
		return ""
	}
	rel, err := filepath.Rel(dir, l.outputs[0])
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

// Outputs returns the output folders of the projects, which Playwright clears when it starts, but none that holds dir.
func (l Listing) Outputs(dir string) []string {
	var out []string
	for _, d := range l.outputs {
		if d != "" && !inside(d, dir) && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func (told configFacts) unit(t Test, fullyParallel bool) (string, bool) {
	if told.Apart == nil {
		return t.Group, fullyParallel
	}
	in, apart := told.Apart[t.ID]
	if in != "" {
		in = t.Project + "\x00" + t.File + "\x00" + in
	}
	return in, apart
}

func listArgs(facts string, args []string) []string {
	return append([]string{"playwright", "test", "--list", "--reporter=json," + filepath.Join(facts, factsScript)}, args...)
}

// List runs npx playwright test --list --reporter=json with the user's arguments and returns every test it reports.
// It fails when Playwright reports a load error, because a spec that does not load drops out of the list.
func (t *Tests) List(ctx context.Context, dir string, args []string) (Listing, error) {
	if dir == "" {
		return Listing{}, fmt.Errorf("%w: empty directory", ErrInvalidInput)
	}
	if err := CheckArgs(args); err != nil {
		return Listing{}, err
	}
	facts, drop, err := factsDir()
	if err != nil {
		return Listing{}, err
	}
	defer drop()
	out, err := t.run.Run(ctx, dir, "npx", listArgs(facts, args)...)
	if err != nil {
		return Listing{}, err
	}
	items, rep, err := parse(out)
	if err != nil {
		return Listing{}, err
	}
	if len(rep.Errors) > 0 {
		return Listing{}, fmt.Errorf("%w: playwright could not load every spec: %s", ErrInvalidInput, strings.TrimSpace(rep.Errors[0].Message))
	}
	return t.listing(items, rep, readFacts(facts)), nil
}

func (t *Tests) listing(items []parsed, rep jsonReport, told configFacts) Listing {
	facts, known := told.Projects, told.Projects != nil
	if !known {
		facts, known = rep.facts()
	}
	l := Listing{Root: rep.Config.RootDir, Version: versionPattern.FindString(rep.Config.Version),
		Workers: rep.Config.Workers, FullyParallel: rep.Config.FullyParallel, Tests: make([]Test, 0, len(items))}
	l.stopAfter = rep.Config.MaxFailures
	l.reach = reachConfig{config: rep.Config.ConfigFile, setup: scripts(rep.Config.GlobalSetup, rep.Config.GlobalTeardown), needed: map[string]bool{},
		server: serverOf(rep.Config.WebServer, filepath.Dir(rep.Config.ConfigFile)),
		served: len(rep.Config.WebServer) > 0 && string(rep.Config.WebServer) != "null"}
	l.Origins = originsOf(rep.Config.WebServer, func(yield func(string)) {
		for _, p := range facts {
			yield(p.BaseURL)
		}
	})
	for _, p := range rep.Config.Projects {
		l.inputs = append(l.inputs, p.TestDir)
		l.outputs = append(l.outputs, p.OutputDir)
		l.reach.testDirs = append(l.reach.testDirs, p.TestDir)
	}
	l.reach.blind = !known
	l.focus, l.after = told.Focus, map[string][]string{}
	for _, p := range facts {
		l.after[p.Name] = append(slices.Clone(p.Dependencies), p.Teardown)
		for _, d := range append(slices.Clone(p.Dependencies), p.Teardown) {
			if d != "" {
				l.reach.needed[d] = true
			}
		}
	}
	l.inputs = append(l.inputs, rep.Config.ConfigFile)
	groups, notes := t.serialGroups(items, rep.Config.RootDir)
	at := make(map[string]int, len(items))
	for i, item := range items {
		if n, again := at[item.test.ID]; again {
			l.Tests[n].Repeat = max(l.Tests[n].Repeat, 1) + 1
			continue
		}
		at[item.test.ID] = len(l.Tests)
		t := item.test
		t.Group = groups[i]
		t.unit, t.apart = told.unit(t, l.FullyParallel)
		l.Tests = append(l.Tests, t)
	}
	l.Notes, l.Reporters, l.Reports = notes, told.Reporters, told.Reports
	l.unread = told.Projects != nil && told.Reporters == nil
	l.Suite = l.Digest()
	return l
}
