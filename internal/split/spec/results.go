package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/versatile-sh/vtc/internal/timing"
)

// ResultsSchema is the version of the results file.
const ResultsSchema = 1

// Pass, Fail and Skip are how a test of a results file ended.
const (
	Pass = "pass"
	Fail = "fail"
	Skip = "skip"
)

// Results is what one shard ran, whatever the runner; a field the runner does not tell is absent. Problems say why the file does
// not prove that its specs ran, and paths of media are relative to the folder of the file.
type Results struct {
	Schema        int          `json:"schema"`
	Runner        string       `json:"runner"`
	RunnerVersion string       `json:"runner_version,omitempty"`
	Browser       *Browser     `json:"browser,omitempty"`
	Shard         *int         `json:"shard,omitempty"`
	Of            *int         `json:"of,omitempty"`
	Pattern       *Pattern     `json:"pattern,omitempty"`
	Specs         []SpecResult `json:"specs"`
	NotRun        *NotRun      `json:"not_run,omitempty"`
	Problems      []string     `json:"problems,omitempty"`
}

// NotRun is the specs that a shard was given and did not run to their end, why, and the recorded time it did not spend on those that have
// one.
type NotRun struct {
	Reason  string   `json:"reason"`
	Specs   []string `json:"specs"`
	SavedMS *int64   `json:"saved_ms,omitempty"`
}

const (
	cancelled = "was cancelled"
	outOfTime = "ran out of its timeout of "
)

// StoppedAfter is the specs that a shard did not start because failed ones reached the max-failures of its options.
func StoppedAfter(failed int, specs []string) *NotRun {
	return &NotRun{Reason: "stopped after " + counted(failed, "failed spec") + ", as max-failures says", Specs: specs}
}

// Cancelled is the specs that had not ended when their shard was cancelled, the one that was running among them.
func Cancelled(specs []string) *NotRun { return &NotRun{Reason: cancelled, Specs: specs} }

// OutOfTime is the specs that had not ended when the step reached its timeout, the one that was running among them.
func OutOfTime(timeout time.Duration, specs []string) *NotRun {
	return &NotRun{Reason: outOfTime + timeout.String(), Specs: specs}
}

// String tells why the shard stopped, what it did not run and the recorded time that this saved.
func (n NotRun) String() string {
	out := fmt.Sprintf("%s, and did not run %s (%s)", n.Reason, counted(len(n.Specs), "spec"), several(n.Specs))
	if n.SavedMS != nil {
		out += fmt.Sprintf(": %s of recorded time not spent", time.Duration(*n.SavedMS)*time.Millisecond)
	}
	return out
}

func (n NotRun) fix() string {
	switch {
	case n.Reason == cancelled:
		return "run its job again, with --earlier to run only what did not pass; if the job ran out of time, raise its limit or plan more shards"
	case strings.HasPrefix(n.Reason, outOfTime):
		return "raise timeout of the step or plan more shards, and run its job again, with --earlier to run only what did not pass"
	}
	return "make the failed specs pass, or run them all with vtc spec test --max-failures 0"
}

// Browser is the browser the specs ran in.
type Browser struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Pattern is what the configuration of the runner selects as specs.
type Pattern struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}

// SpecResult is one spec that ran, when, the time of its tests, its media, and Error when it failed outside a test. FromAttempt is the
// earlier attempt at the shard that it passed in, 0 for a spec that ran in this one.
type SpecResult struct {
	Path        string       `json:"path"`
	FromAttempt int          `json:"from_attempt,omitempty"`
	MS          *int64       `json:"ms,omitempty"`
	StartedAt   *time.Time   `json:"started_at,omitempty"`
	EndedAt     *time.Time   `json:"ended_at,omitempty"`
	Error       string       `json:"error,omitempty"`
	Video       string       `json:"video,omitempty"`
	Screenshots []Screenshot `json:"screenshots,omitempty"`
	Tests       []TestResult `json:"tests"`
}

// Screenshot is one picture a spec left; the runner ties it to the spec, not to a test.
type Screenshot struct {
	Path    string     `json:"path"`
	Name    string     `json:"name,omitempty"`
	TakenAt *time.Time `json:"taken_at,omitempty"`
	Width   int        `json:"width,omitempty"`
	Height  int        `json:"height,omitempty"`
}

// TestResult is one test: Result is pass, fail or skip, State the word of the runner, Title its path of titles, and Attempts the state
// of each attempt in the order they ran.
type TestResult struct {
	Name     string   `json:"name"`
	Title    []string `json:"title,omitempty"`
	Result   string   `json:"result"`
	State    string   `json:"state,omitempty"`
	MS       *int64   `json:"ms,omitempty"`
	Attempts []string `json:"attempts,omitempty"`
	Message  string   `json:"message,omitempty"`
}

const (
	attemptPassed = "passed"
	attemptFailed = "failed"
)

// TestName names a test of the spec at path the same way in every run and shard.
func TestName(path string, t TestResult) string { return path + nameSep + t.Name }

// Flaky reports whether the test failed at least once and passed at least once.
func (t TestResult) Flaky() bool {
	return slices.Contains(t.Attempts, attemptPassed) && slices.Contains(t.Attempts, attemptFailed)
}

// Failed reports whether the spec or one of its tests failed.
func (s SpecResult) Failed() bool {
	return s.Error != "" || slices.ContainsFunc(s.Tests, func(t TestResult) bool { return t.Result == Fail })
}

// Flaky reports whether the spec passed and one of its tests only on a retry.
func (s SpecResult) Flaky() bool {
	return !s.Failed() && slices.ContainsFunc(s.Tests, TestResult.Flaky)
}

// Failed reports whether a spec failed or did not run, or the results prove nothing.
func (r Results) Failed() bool {
	return len(r.Problems) > 0 || r.NotRun != nil || slices.ContainsFunc(r.Specs, SpecResult.Failed)
}

// Bytes encodes the results as indented JSON ending in a newline.
func (r Results) Bytes() ([]byte, error) {
	r.Schema = ResultsSchema
	return encode(r)
}

// ReadResults decodes a results file and refuses one that is cut short, of another version or that names a spec twice, as run or not.
func ReadResults(data []byte) (Results, error) {
	var r Results
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return Results{}, refuse("no results: the shard stopped before vtc read what the runner wrote", "read the log of the shard")
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return Results{}, refuse("a results file that is not JSON: "+err.Error(), "read the log of the shard: vtc did not write its results")
	}
	if r.Schema != ResultsSchema {
		return Results{}, refuse(fmt.Sprintf("a results file of schema %d", r.Schema), "use one build of vtc for every shard and the check")
	}
	all := r.Paths()
	if r.NotRun != nil {
		all = append(all, r.NotRun.Specs...)
	}
	seen := map[string]bool{}
	for _, p := range all {
		if p == "" || seen[p] {
			return Results{}, refuse(fmt.Sprintf("a results file that names the spec %q twice or not at all", p), "run the shard again with vtc")
		}
		seen[p] = true
	}
	for _, s := range r.Specs {
		for _, t := range s.Tests {
			if t.Result != Pass && t.Result != Fail && t.Result != Skip {
				return Results{}, refuse(fmt.Sprintf("a results file with the outcome %q", t.Result), "use one build of vtc for every shard and the check")
			}
		}
	}
	return r, nil
}

// Paths returns the specs that ran, in order.
func (r Results) Paths() []string {
	out := make([]string, len(r.Specs))
	for i, s := range r.Specs {
		out[i] = s.Path
	}
	return out
}

// TimingRun is the time of each spec that passed and told one, and which specs failed or were flaky; a failed spec tells nothing
// about how long it takes.
func (r Results) TimingRun(at time.Time) timing.Run {
	run := timing.Run{At: at, Ended: map[string]string{}}
	for _, s := range r.Specs {
		switch {
		case s.Failed():
			run.Ended[s.Path] = timing.Failed
			continue
		case s.Flaky():
			run.Ended[s.Path] = timing.Flaky
		case s.MS == nil:
			run.Ended[s.Path] = timing.Passed
		}
		if s.MS != nil {
			run.Units = append(run.Units, timing.Result{Unit: s.Path, Milliseconds: *s.MS, Pass: true})
		}
	}
	return run
}

func value(ms *int64) int64 {
	if ms == nil {
		return 0
	}
	return *ms
}

// Took is the summed time of the specs.
func (r Results) Took() time.Duration {
	var ms int64
	for _, s := range r.Specs {
		ms += value(s.MS)
	}
	return time.Duration(ms) * time.Millisecond
}

// Collect reads what one shard, run in dir over the planned specs of the listed ones, left in the results folder; record is the folder
// of the results file. Whatever keeps them from proving that each planned spec ran, once, and that no other did becomes a problem.
func (o Options) Collect(dir, results, record string, planned, listed []string) (Results, error) {
	var out Results
	var err error
	if o.By == Cypress {
		out, err = o.collectCypress(dir, results, record)
	} else {
		out, err = o.collectJUnit(dir, results, listed)
	}
	if errors.Is(err, ErrInvalidInput) {
		return Broken(o.By, err), nil
	}
	if err != nil {
		return Results{}, err
	}
	return o.judged(out, planned), nil
}

// Interrupted is Collect for a shard that was stopped while its command ran; given holds why and every spec of the command. Only what Cypress
// told of a spec as it ended counts: a command that is stopped may write a JUnit file that hides which spec it cut short.
func (o Options) Interrupted(dir, results, record string, given *NotRun) (Results, error) {
	if o.By != Cypress {
		return Results{Runner: o.By, Specs: []SpecResult{}, NotRun: given}, nil
	}
	told, err := toldByCypress(results)
	if err != nil {
		return Results{}, err
	}
	out, err := told.results(folders(dir), folders(record))
	if errors.Is(err, ErrInvalidInput) {
		return Broken(o.By, err), nil
	}
	if err != nil {
		return Results{}, err
	}
	if out.NotRun == nil {
		out.NotRun = &NotRun{Reason: given.Reason, Specs: given.Specs}
	}
	if out = o.judged(out, given.Specs); out.NotRun != nil && len(told.Include) == 0 {
		return out, nil
	}
	return o.withPattern(dir, told, out)
}

func (o Options) judged(out Results, planned []string) Results {
	out.Specs = sortedSpecs(out.Specs)
	ran := out.Paths()
	if foreign := without(ran, planned); len(foreign) > 0 {
		out.Problems = append(out.Problems, fmt.Sprintf("%s (fix: %s)", foreignTo(foreign), o.foreignFix()))
	}
	missing := without(planned, ran)
	if out.NotRun != nil {
		rest := without(missing, out.NotRun.Specs)
		out.NotRun.Specs, missing = without(missing, rest), rest
		if len(out.NotRun.Specs) == 0 {
			out.NotRun = nil
		}
	}
	if len(missing) > 0 {
		out.Problems = append(out.Problems, fmt.Sprintf("no result of %s (fix: %s)", several(missing), o.missingFix()))
	}
	return out
}

// CollectOne is Collect for a command that was given the spec at path alone and ended with failure, "" for exit 0. A failure that no
// test explains is one of the spec, also when the command left no JUnit file; the results hold that spec and no other.
func (o Options) CollectOne(dir, results, path, failure string, listed []string) (Results, error) {
	out, err := o.collectJUnit(dir, results, listed)
	if failure != "" && len(out.Specs)+len(out.Problems) == 0 && (err == nil || errors.Is(err, errNoJUnit)) {
		out, err = Results{Runner: o.By, Specs: []SpecResult{{Path: path, Tests: []TestResult{}}}}, nil
	}
	if errors.Is(err, ErrInvalidInput) {
		out, err = Broken(o.By, err), nil
	}
	if err != nil {
		return Results{}, err
	}
	out = o.judged(out, []string{path})
	out.Specs = slices.DeleteFunc(out.Specs, func(s SpecResult) bool { return s.Path != path })
	for i := range out.Specs {
		if failure != "" && !out.Specs[i].Failed() {
			out.Specs[i].Error = fmt.Sprintf("the command ended with %s and names no failed test (fix: read the log of the shard)", failure)
		}
	}
	return out, nil
}

var errNoJUnit = fmt.Errorf("%w: the command wrote no JUnit file", ErrInvalidInput)

// Broken is the results of a shard of the splitter by that left none to read, with the reason as their problem.
func Broken(by string, why error) Results {
	return Results{Runner: by, Specs: []SpecResult{}, Problems: []string{problemOf(why)}}
}

func problemOf(err error) string {
	return strings.Replace(err.Error(), ErrInvalidInput.Error()+": ", "", 1)
}

func without(specs, known []string) []string {
	in := make(map[string]bool, len(known))
	for _, p := range known {
		in[p] = true
	}
	return slices.DeleteFunc(slices.Clone(specs), func(p string) bool { return in[p] })
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func foreignTo(specs []string) string { return "ran " + several(specs) + ", which it was not given" }

const named = 10

func several(names []string) string {
	if more := len(names) - named; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:named], ", "), more)
	}
	return strings.Join(names, ", ")
}

func (o Options) foreignFix() string {
	if o.Unit == UnitName {
		return "make command select exactly the names it is given, and leave out of list a name that runs with another, such as a nested class"
	}
	return "make command run only the specs it is given"
}

func (o Options) missingFix() string {
	if o.By == Cypress {
		return "read the log of the shard; if Cypress left the spec out, make files match the specPattern of its configuration"
	}
	if o.Unit == UnitName {
		return "read the log of the shard; make list print the name as the runner writes it in classname, and leave out a name that holds no test"
	}
	return "read the log of the shard; a spec with no test leaves nothing in JUnit, so leave it out of files or list when it has none"
}

func (o Options) collectJUnit(dir, results string, listed []string) (Results, error) {
	files, err := walk(results, func(string) bool { return true }, everywhere, true)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Results{}, err
	}
	var docs, others []string
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f.Path), ".xml") {
			docs = append(docs, f.Path)
		} else {
			others = append(others, f.Path)
		}
	}
	if len(docs) == 0 {
		only := ""
		if len(others) > 0 {
			only = ", only " + several(others)
		}
		return Results{}, fmt.Errorf("%w%s (fix: make command write its .xml files into {results}, and read the log if the runner stopped before)", errNoJUnit, only)
	}
	m := newMatcher(o, dir, listed)
	for _, name := range docs {
		raw, err := os.ReadFile(filepath.Clean(filepath.Join(results, filepath.FromSlash(name))))
		if err != nil {
			return Results{}, err
		}
		if err := m.read(name, raw); err != nil {
			m.problem(problemOf(err), "")
		}
	}
	return m.results(), nil
}

const maxMessage = 8 << 10

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")

func plain(s string) string {
	s = strings.TrimSpace(ansi.ReplaceAllString(strings.ToValidUTF8(s, "\uFFFD"), ""))
	if len(s) <= maxMessage {
		return s
	}
	cut := maxMessage
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s\n[%d bytes cut]", s[:cut], len(s)-cut)
}

func numbered(tests []TestResult) []TestResult {
	seen := map[string]int{}
	taken := map[string]bool{}
	for _, t := range tests {
		taken[t.Name] = true
	}
	for i, t := range tests {
		seen[t.Name]++
		for n := seen[t.Name]; n > 1; n++ {
			if name := fmt.Sprintf("%s #%d", t.Name, n); !taken[name] {
				tests[i].Name, taken[name], seen[t.Name] = name, true, n
				break
			}
		}
	}
	return tests
}
