package spec

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// CypressDriver is the Node script that runs the specs of one shard through the Module API of Cypress.
//
//go:embed cypress.js
var CypressDriver string

const (
	cypressDriver    = "vtc.cjs"
	cypressFile      = "cypress.json"
	cypressEvents    = "events"
	cypressCancelled = "cancelled"
)

var cypressRefused = map[string]string{
	"--spec": "vtc chooses the specs of each shard", "-s": "vtc chooses the specs of each shard",
	"--shard": "vtc chooses the shard", "--workers": "each shard is one Cypress process, and vtc spec test --workers runs several shards at once",
	"--parallel": "vtc balances the shards", "--record": "vtc shards do not record", "--key": "vtc shards do not record", "-k": "vtc shards do not record",
	"--group": "vtc shards do not record", "--ci-build-id": "vtc shards do not record", "--tag": "vtc shards do not record", "-t": "vtc shards do not record",
	"--no-exit":                    "a shard must end",
	"--auto-cancel-after-failures": "vtc shards do not record; set max-failures in the split options instead",
	"--project":                    "set dir: of the step to the project", "-P": "set dir: of the step to the project",
}

var cypressFolders = []string{"screenshotsFolder", "videosFolder", "downloadsFolder"}

func checkCypressArgs(args []string) (component bool, err error) {
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if len(a) > 2 && a[0] == '-' && a[1] != '-' {
			name = a[:2]
		}
		if why, ok := cypressRefused[name]; ok {
			return false, refuse(fmt.Sprintf("the Cypress argument %s", a), "remove it from args and run: "+why)
		}
		for _, f := range cypressFolders {
			if strings.Contains(a, f) {
				return false, refuse(fmt.Sprintf("the Cypress argument %s sets %s", a, f), "remove it: vtc gives each shard folders of its own, so no shard empties those of another")
			}
		}
		if name == "--component" {
			component = true
		}
	}
	return component, nil
}

// SetsPort says whether args gives Cypress a port, which two of them on one machine cannot share.
func (o Options) SetsPort() bool {
	return o.By == Cypress && slices.ContainsFunc(o.Args, func(a string) bool {
		return a == "--port" || strings.HasPrefix(a, "--port=") || strings.HasPrefix(a, "-p")
	})
}

type cypressReport struct {
	Version string `json:"version"`
	Browser struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"browser"`
	Error   string        `json:"error"`
	Include []string      `json:"include"`
	Exclude []string      `json:"exclude"`
	Runs    []cypressSpec `json:"runs"`

	stopped int
	waiting []string
}

type cypressEvent struct {
	cypressReport
	Specs   []string     `json:"specs"`
	Run     *cypressSpec `json:"run"`
	Stopped int          `json:"stopped"`
}

type cypressSpec struct {
	Spec        string        `json:"spec"`
	StartedAt   string        `json:"started_at"`
	EndedAt     string        `json:"ended_at"`
	Duration    *float64      `json:"duration"`
	Failures    int           `json:"failures"`
	Error       string        `json:"error"`
	Video       string        `json:"video"`
	Screenshots []cypressShot `json:"screenshots"`
	Tests       []cypressTest `json:"tests"`
}

type cypressShot struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	TakenAt string `json:"taken_at"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

type cypressTest struct {
	Title    []string `json:"title"`
	State    string   `json:"state"`
	Duration *float64 `json:"duration"`
	Message  string   `json:"message"`
	Attempts []string `json:"attempts"`
}

func rounded(ms *float64) *int64 {
	if ms == nil || *ms < 0 {
		return nil
	}
	out := int64(math.Round(*ms))
	return &out
}

func instant(s string) *time.Time {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	at = at.UTC()
	return &at
}

func (b bases) media(p string) string {
	if p == "" {
		return ""
	}
	rel := b.relative(p)
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return ""
	}
	if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return rel
}

func (o Options) collectCypress(dir, results, record string) (Results, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(results, cypressFile)))
	if errors.Is(err, os.ErrNotExist) {
		return Results{}, refuse("Cypress left no results", "read the log of the shard; install the project and its binary with npm ci and npx cypress install")
	}
	if err != nil {
		return Results{}, err
	}
	var rep cypressReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		return Results{}, refuse("the results of Cypress are not JSON: "+err.Error(), "read the log of the shard and run it again")
	}
	if rep.Error != "" {
		told, err := toldByCypress(results)
		if err != nil {
			return Results{}, err
		}
		if told.stopped > 0 {
			rep = told
		}
	}
	out, err := rep.results(folders(dir), folders(record))
	if err != nil {
		return Results{}, err
	}
	if rep.Error != "" {
		out.Problems = append(out.Problems, "Cypress could not run: "+plain(rep.Error)+" (fix: read the log of the shard, which holds what Cypress printed, such as a browser that is not installed, a configuration that does not load or a spec outside specPattern)")
		return out, nil
	}
	return o.withPattern(dir, rep, out)
}

func toldByCypress(results string) (cypressReport, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(results, cypressEvents)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return cypressReport{}, err
	}
	var rep cypressReport
	for line := range bytes.Lines(raw) {
		var e cypressEvent
		switch {
		case json.Unmarshal(line, &e) != nil:
		case e.Run != nil:
			rep.Runs = append(rep.Runs, *e.Run)
		case e.Stopped > 0:
			rep.stopped = e.Stopped
		case e.Specs != nil:
			rep = e.cypressReport
			rep.waiting = e.Specs
		}
	}
	rep.waiting = slices.DeleteFunc(rep.waiting, func(p string) bool {
		return slices.ContainsFunc(rep.Runs, func(r cypressSpec) bool { return r.Spec == p })
	})
	return rep, nil
}

func (rep cypressReport) results(at, kept bases) (Results, error) {
	out := Results{Runner: Cypress, RunnerVersion: rep.Version, Specs: []SpecResult{}}
	if rep.Browser.Name != "" {
		out.Browser = &Browser{Name: rep.Browser.Name, Version: rep.Browser.Version}
	}
	if len(rep.Include) > 0 {
		out.Pattern = &Pattern{Include: rep.Include, Exclude: append([]string{}, rep.Exclude...)}
	}
	seen := map[string]bool{}
	for _, r := range rep.Runs {
		s, err := r.result(at, kept)
		if err != nil {
			return Results{}, err
		}
		if seen[s.Path] {
			out.Problems = append(out.Problems, s.Path+" ran twice in one shard (fix: run the shard again, and report it if it stays)")
			continue
		}
		seen[s.Path] = true
		out.Specs = append(out.Specs, s)
	}
	if rep.stopped > 0 {
		waiting := make([]string, len(rep.waiting))
		for i, p := range rep.waiting {
			waiting[i] = at.relative(filepath.ToSlash(p))
		}
		out.NotRun = StoppedAfter(rep.stopped, waiting)
	}
	return out, nil
}

func (o Options) withPattern(dir string, rep cypressReport, out Results) (Results, error) {
	odd, err := o.unplanned(dir, folders(dir), rep, out.Specs)
	if errors.Is(err, ErrInvalidInput) {
		odd, err = problemOf(err), nil
	}
	if err != nil {
		return Results{}, err
	}
	if odd != "" {
		out.Problems = append(out.Problems, odd)
	}
	return out, nil
}

func (r cypressSpec) result(at, kept bases) (SpecResult, error) {
	s := SpecResult{Path: at.relative(filepath.ToSlash(r.Spec)), MS: rounded(r.Duration), StartedAt: instant(r.StartedAt), EndedAt: instant(r.EndedAt),
		Error: plain(r.Error), Video: kept.media(r.Video), Tests: []TestResult{}}
	for _, shot := range r.Screenshots {
		if p := kept.media(shot.Path); p != "" {
			s.Screenshots = append(s.Screenshots, Screenshot{Path: p, Name: shot.Name, TakenAt: instant(shot.TakenAt), Width: shot.Width, Height: shot.Height})
		}
	}
	for _, t := range r.Tests {
		one := TestResult{Name: strings.Join(t.Title, nameSep), Title: t.Title, State: t.State, MS: rounded(t.Duration), Attempts: t.Attempts, Message: plain(t.Message)}
		switch t.State {
		case "passed":
			one.Result = Pass
		case "failed":
			one.Result = Fail
		case "pending", "skipped":
			one.Result = Skip
		default:
			return SpecResult{}, refuse(fmt.Sprintf("%s: the test %q ended in the unknown state %q", s.Path, one.Name, t.State), "report it with the version of Cypress")
		}
		s.Tests = append(s.Tests, one)
	}
	if r.Failures > 0 && !s.Failed() {
		s.Error = fmt.Sprintf("Cypress counts %d failures and names no failed test (fix: read the log of the shard)", r.Failures)
	}
	s.Tests = numbered(s.Tests)
	return s, nil
}

func (o Options) unplanned(dir string, at bases, rep cypressReport, ran []SpecResult) (string, error) {
	if len(rep.Include) == 0 {
		return "Cypress did not tell its specPattern, so a spec that files leaves out cannot be found (fix: use a version of Cypress whose Module API returns config)", nil
	}
	theirs, err := cypressGlobs(dir, at, rep)
	if err != nil {
		return "", err
	}
	mine, err := compileAll(o.Files)
	if err != nil {
		return "", err
	}
	for _, s := range ran {
		if !chooses(theirs, s.Path) {
			return fmt.Sprintf("Cypress ran %s, and vtc reads its specPattern as one that leaves it out (fix: %s)", s.Path, writeAs), nil
		}
	}
	modules := strings.Contains(strings.Join(slices.Concat(rep.Include, []string(at)), "\n"), "node_modules")
	files, err := walk(dir, func(p string) bool { return chooses(theirs, p) && !selects(mine, p) }, everywhere, modules)
	if err != nil || len(files) == 0 {
		return "", err
	}
	fix := "make files match specPattern, or add what should not run to excludeSpecPattern, such as **/*.skip.cy.js or folder/**"
	if o.Component {
		fix += "; Cypress leaves the end-to-end specs out of a component run without telling, so add them to excludeSpecPattern of component"
	}
	return fmt.Sprintf("the specPattern of Cypress selects %s, and no glob of files does (fix: %s)", several(Paths(files)), fix), nil
}
