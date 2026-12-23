// Package spec splits a suite into shards of whole specs, files or names a runner selects by, and proves every spec ran exactly once.
package spec

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Name is the splitter that runs any command over its specs and reads JUnit.
const Name = "spec"

// Cypress is the preset of the splitter that runs Cypress through its Module API.
const Cypress = "cypress"

// UnitFile makes each spec a file; UnitName makes it a name the runner selects by: a class, a package, a test binary.
const (
	UnitFile = "file"
	UnitName = "name"
)

// JoinSpace gives a command separate words for each spec; JoinComma, like any other text, gives it one word with every spec.
const (
	JoinSpace = "space"
	JoinComma = "comma"
)

// ProcessShard runs the command once for all specs of a shard, ProcessSpec once for each of them.
const (
	ProcessShard = "shard"
	ProcessSpec  = "spec"
)

const (
	specsMark   = "{specs}"
	resultsMark = "{results}"
	eachMark    = "{}"
	cypressRun  = "npx cypress run"
)

// ErrInvalidInput reports options, a plan or results that break a rule; the message names the fix.
var ErrInvalidInput = errors.New("invalid input")

var cypressDefaultFiles = []string{"cypress/e2e/**/*.cy.{js,jsx,ts,tsx}"}

const (
	maxFailed   = "max-failed"
	maxFlaky    = "max-flaky"
	maxFailures = "max-failures"
)

// Options is what a split step asks for: By names the splitter, Unit what a spec is, Files or ListCmd the specs, Command or Args what one
// shard runs, Each, Join and Process how it is given its specs, MaxFailures how many may fail before it starts no other, 0 for any number.
type Options struct {
	By          string
	Unit        string
	Files       []string
	ListCmd     string
	Command     string
	Each        string
	Join        string
	Process     string
	Args        []string
	Component   bool
	MaxFailures int
	Start       time.Duration
	Timed       bool
	Default     time.Duration
}

// ParseOptions reads the split options of a step split by by; a cypress step must have the run its args describe.
func ParseOptions(by string, run []string, given map[string][]string) (Options, error) {
	o := Options{By: by, Unit: UnitFile, Each: eachMark, Join: JoinSpace, Process: ProcessShard}
	keys := make([]string, 0, len(given))
	for k := range given {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if err := o.set(key, given[key]); err != nil {
			return Options{}, err
		}
	}
	if by == Cypress {
		return o.cypress(run)
	}
	return o, o.generic()
}

func (o *Options) set(key string, vals []string) error {
	if key == "overhead" || key == "default" {
		d, err := time.ParseDuration(strings.Join(vals, " "))
		if err != nil || d < 0 {
			return refuse(fmt.Sprintf("the option %s is not a duration", key), fmt.Sprintf("set %s: 10s", key))
		}
		if key == "default" {
			o.Default = d
			return nil
		}
		o.Start, o.Timed = d, true
		return nil
	}
	if key == maxFailed || key == maxFlaky {
		if _, ok := number(vals); !ok {
			return refuse(fmt.Sprintf("the option %s is not a number of tests", key), fmt.Sprintf("set %s: 3, or 0 to allow none", key))
		}
		return nil
	}
	if key == maxFailures {
		n, _ := number(vals)
		if n < 1 {
			return refuse("the option max-failures is not a number of specs from 1", "set max-failures: 1 to start no other spec after the first that fails, or leave it out to run every one")
		}
		o.MaxFailures = n
		return nil
	}
	if key == "files" {
		o.Files = vals
		return nil
	}
	if o.By == Cypress {
		if key != "args" {
			return refuse(fmt.Sprintf("the unknown cypress option %q", key), "cypress takes args, files, overhead, default, max-failures, max-failed and max-flaky")
		}
		o.Args = vals
		return nil
	}
	field := map[string]*string{"unit": &o.Unit, "list": &o.ListCmd, "command": &o.Command, "each": &o.Each, "join": &o.Join, "process": &o.Process}[key]
	if field == nil {
		return refuse(fmt.Sprintf("the unknown spec option %q", key), "spec takes unit, files or list, command, each, join, process, overhead, default, max-failures, max-failed and max-flaky")
	}
	if len(vals) != 1 || vals[0] == "" || (key != "join" && strings.TrimSpace(vals[0]) == "") {
		return refuse(fmt.Sprintf("the option %s is not one text", key), fmt.Sprintf("give %s one text, in quotes when it starts with a sign of YAML such as | or {", key))
	}
	*field = vals[0]
	return nil
}

func number(vals []string) (int, bool) {
	n, err := strconv.Atoi(strings.Join(vals, " "))
	return n, err == nil && n >= 0
}

func (o *Options) generic() error {
	if o.Unit != UnitFile && o.Unit != UnitName {
		return refuse(fmt.Sprintf("the unit %q", o.Unit), "set unit: file, or unit: name for classes, packages or test binaries")
	}
	if o.Unit == UnitName && (len(o.Files) > 0 || o.ListCmd == "") {
		return refuse("unit: name takes its specs from list, not from files", "set list: to a command that prints one name per line, and remove files")
	}
	if (len(o.Files) == 0) == (o.ListCmd == "") {
		return refuse("needs one of files and list", "set files: to the globs of the spec files, or list: to a command that prints one path per line")
	}
	if _, err := compileAll(o.Files); err != nil {
		return err
	}
	if n := strings.Count(o.Each, eachMark); n != 1 {
		return refuse(fmt.Sprintf("an each that holds {} %d times", n), "write {} once in each, where the spec goes, for example each: --tests {}")
	}
	if o.Join == JoinSpace && strings.ContainsAny(o.Each, "'\"`") {
		return refuse("quotes in each", "take the quotes out: with join: space each part of each is one word, and vtc quotes it")
	}
	if o.Process != ProcessShard && o.Process != ProcessSpec {
		return refuse(fmt.Sprintf("the process %q", o.Process), "set process: shard to run command once for the specs of a shard, or process: spec to run it once for each")
	}
	if o.Command == "" {
		return refuse("no command", "set command: to what one shard runs, for example pytest {specs} --junitxml={results}/junit.xml")
	}
	for _, mark := range []string{specsMark, resultsMark} {
		if n := strings.Count(o.Command, mark); n != 1 {
			return refuse(fmt.Sprintf("a command that holds %s %d times", mark, n), "write "+mark+" once in command")
		}
		if quoted(o.Command, mark) {
			return refuse(fmt.Sprintf("a command with %s inside quotes", mark), "take "+mark+" out of the quotes: vtc quotes what it puts there")
		}
	}
	_, err := o.StopAfter(o.MaxFailures)
	return err
}

// StopAfter returns the options of a shard that starts no other spec once n of them failed, or that runs every one with n 0.
func (o Options) StopAfter(n int) (Options, error) {
	if n > 0 && o.By == Name && o.Process != ProcessSpec {
		return Options{}, refuse("max-failures for a command that gets every spec of the shard at once, which vtc cannot stop between two", "set process: spec, so vtc runs command once for each spec")
	}
	o.MaxFailures = n
	return o, nil
}

func (o *Options) cypress(run []string) (Options, error) {
	var err error
	if o.Component, err = checkCypressArgs(o.Args); err != nil {
		return Options{}, err
	}
	want := strings.Join(slices.Concat([]string{cypressRun}, quoteAll(o.Args)), " ")
	if run != nil && (len(run) != 1 || strings.Join(strings.Fields(run[0]), " ") != want) {
		return Options{}, refuse("a run that does not match its split options", "set run: "+want+", so the plain run and the shards run Cypress with the same arguments")
	}
	if len(o.Files) == 0 {
		if o.Component {
			return Options{}, refuse("--component without files", "set files: to the globs of the component specs, as in the specPattern of the Cypress configuration")
		}
		o.Files = slices.Clone(cypressDefaultFiles)
	}
	if _, err := compileAll(o.Files); err != nil {
		return Options{}, err
	}
	return *o, nil
}

func refuse(problem, fix string) error {
	return fmt.Errorf("%w: %s (fix: %s)", ErrInvalidInput, problem, fix)
}

func quoted(command, mark string) bool {
	at := strings.Index(command, mark)
	var in byte
	for i := 0; i < at; i++ {
		c := command[i]
		switch {
		case c == '\\' && in != '\'':
			i++
		case in == 0 && (c == '\'' || c == '"' || c == '`'):
			in = c
		case c == in:
			in = 0
		}
	}
	return in != 0
}

var safeWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote returns s as one sh word.
func Quote(s string) string {
	if safeWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteAll(words []string) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = Quote(w)
	}
	return out
}

const (
	maxWord  = 120 << 10
	maxWords = 700 << 10
)

// ListingMark stands between the specs of a shard and the packed listing on the command line of vtc spec collect.
const ListingMark = "--"

// Pack is the listing as a few short shell words, for ShardCommand; a shard matches its tests against every listed spec, so one that
// belongs to another shard is found.
func Pack(listed []string) ([]string, error) {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, flate.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, strings.Join(listed, "\n")); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	var out []string
	for part := range slices.Chunk([]byte(base64.RawStdEncoding.EncodeToString(b.Bytes())), maxWord) {
		out = append(out, string(part))
	}
	return out, nil
}

// Unpack returns the listing that Pack wrote.
func Unpack(words []string) ([]string, error) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.Join(words, ""))
	if err == nil {
		raw, err = io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
	}
	if err != nil {
		return nil, refuse("a listing that cannot be read: "+err.Error(), "let vtc write the command of the shard")
	}
	return strings.Split(string(raw), "\n"), nil
}

type collector struct {
	Unit        string   `json:"unit,omitempty"`
	Files       []string `json:"files,omitempty"`
	Component   bool     `json:"component,omitempty"`
	Command     string   `json:"command,omitempty"`
	Each        string   `json:"each,omitempty"`
	Join        string   `json:"join,omitempty"`
	MaxFailures int      `json:"max_failures,omitempty"`
}

type cypressStart struct {
	Args []string `json:"args"`
	Max  int      `json:"max,omitempty"`
}

// Collector returns the options that Collect and SpecCommand need, from the JSON that ShardCommand wrote for the splitter by.
func Collector(by, encoded string) (Options, error) {
	var c collector
	if err := json.Unmarshal([]byte(encoded), &c); err != nil || (by != Name && by != Cypress) {
		return Options{}, refuse("options of a shard that vtc did not write", "let vtc write the command of the shard")
	}
	return Options{By: by, Unit: c.Unit, Files: c.Files, Component: c.Component, Command: c.Command, Each: c.Each, Join: c.Join, MaxFailures: c.MaxFailures}, nil
}

// SpecCommand is the shell line that runs the spec at path alone and writes what it tells into the folder results.
func (o Options) SpecCommand(results, path string) string {
	return o.fill(Quote(results), o.words([]string{path}))
}

// StartCommand is the shell line that runs the specs of a shard in one process and leaves what it tells in the folder results, for Collect
// or Interrupted; it puts the driver of Cypress there first.
func (o Options) StartCommand(results string, specs []string) (string, error) {
	if o.By != Cypress {
		return o.fill(Quote(results), o.words(specs)), nil
	}
	driver := filepath.Join(results, cypressDriver)
	if err := os.WriteFile(driver, []byte(CypressDriver), 0o600); err != nil {
		return "", err
	}
	start, err := o.driverStart()
	return strings.Join(slices.Concat([]string{"node", Quote(driver), start}, quoteAll(specs)), " "), err
}

// Cancel makes the driver that StartCommand put into the folder results record no spec from now on, for the moment before its command is
// stopped: a spec whose browser was stopped did not fail.
func (o Options) Cancel(results string) error {
	if o.By != Cypress {
		return nil
	}
	return os.WriteFile(filepath.Join(results, cypressCancelled), nil, 0o600)
}

func (o Options) driverStart() (string, error) {
	start, err := inline(cypressStart{Args: append([]string{}, o.Args...), Max: o.MaxFailures})
	return Quote(start), err
}

func (o Options) fill(results string, words []string) string {
	return strings.Replace(strings.Replace(o.Command, resultsMark, results, 1), specsMark, strings.Join(quoteAll(words), " "), 1)
}

// ShardCommand is the shell line of one shard over specs of the packed listing: it runs the command, keeps its exit status and has
// self, the path of vtc, turn what the runner wrote into the results file $VTC_RESULTS.
func (o Options) ShardCommand(self string, specs, packed []string) (string, error) {
	if len(specs) == 0 {
		return "", refuse("a shard with no spec, which would run every one", "plan fewer shards")
	}
	words := specs
	if o.Process != ProcessSpec {
		words = o.words(specs)
	}
	longest, size := 0, 0
	for _, w := range slices.Concat(words, packed) {
		longest, size = max(longest, len(w)), size+len(w)+1
	}
	if longest > maxWord || size > maxWords {
		return "", refuse(fmt.Sprintf("%d specs of %d bytes for one shard, more than a command line holds", len(specs), size), "plan more shards")
	}
	keep := collector{Unit: o.Unit}
	switch {
	case o.By == Cypress:
		keep, packed = collector{Files: o.Files, Component: o.Component}, nil
	case o.Process == ProcessSpec:
		keep.Command, keep.Each, keep.Join, keep.MaxFailures = o.Command, o.Each, o.Join, o.MaxFailures
	}
	encoded, err := inline(keep)
	if err != nil {
		return "", err
	}
	vtc := Quote(self) + " spec "
	listing := ""
	if len(packed) > 0 {
		listing = " " + ListingMark + " " + strings.Join(quoteAll(packed), " ")
	}
	if o.Process == ProcessSpec {
		return vtc + "each " + o.By + " " + Quote(encoded) + " " + strings.Join(quoteAll(specs), " ") + listing + ` > "$VTC_RESULTS"`, nil
	}
	command := o.fill(`"$vtc_d"`, words)
	if o.By == Cypress {
		start, err := o.driverStart()
		if err != nil {
			return "", err
		}
		command = vtc + `cypress-driver > "$vtc_d/` + cypressDriver + `" && node "$vtc_d/` + cypressDriver + `" ` + start + ` "$@"`
	}
	return "set -- " + strings.Join(quoteAll(specs), " ") + "; vtc_d=$(mktemp -d) || exit 1; (" + command + "\n); vtc_s=$?; " +
		vtc + "collect " + o.By + " " + Quote(encoded) + ` "$vtc_d" "$@"` + listing + ` > "$VTC_RESULTS" || vtc_s=1; rm -rf "$vtc_d"; exit "$vtc_s"`, nil
}

func inline(v any) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n"), err
}

func (o Options) words(specs []string) []string {
	if o.By == Cypress {
		return []string{strings.Join(specs, ",")}
	}
	parts := []string{o.Each}
	if o.Join == JoinSpace {
		parts = strings.Fields(o.Each)
	}
	out := make([]string, 0, len(specs)*len(parts))
	for _, s := range specs {
		for _, p := range parts {
			out = append(out, strings.Replace(p, eachMark, s, 1))
		}
	}
	if o.Join == JoinSpace {
		return out
	}
	return []string{strings.Join(out, o.between())}
}

func (o Options) between() string {
	if o.Join == JoinComma {
		return ","
	}
	return o.Join
}

var punctuation = strings.NewReplacer("::", ".", "/", ".", "#", ".", "$", ".")

func (o Options) reading(spec string) string {
	if o.Unit == UnitName {
		return punctuation.Replace(spec)
	}
	return strings.ReplaceAll(strings.TrimSuffix(spec, path.Ext(spec)), "/", ".")
}

// WholeCommand is the shell line of the unsplit run: it asks self, the path of vtc, for the shard command of every listed spec and runs it.
func WholeCommand(by, self string, given map[string][]string) (string, error) {
	encoded, err := json.Marshal(given)
	if err != nil {
		return "", err
	}
	return "vtc_c=$(" + Quote(self) + " spec whole " + by + " " + Quote(string(encoded)) + `) || exit 1; eval "$vtc_c"`, nil
}
