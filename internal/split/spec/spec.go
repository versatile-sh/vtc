// Package spec splits a suite into shards of whole spec files, reads what each shard ran and proves every spec ran exactly once.
package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Name is the splitter that runs any command over spec files and reads JUnit.
const Name = "spec"

// Cypress is the preset of the splitter that runs Cypress through its Module API.
const Cypress = "cypress"

// JoinSpace gives a command one word per spec; JoinComma gives it one word with every spec.
const (
	JoinSpace = "space"
	JoinComma = "comma"
)

const (
	specsMark   = "{specs}"
	resultsMark = "{results}"
	cypressRun  = "npx cypress run"
)

// ErrInvalidInput reports options, a plan or results that break a rule; the message names the fix.
var ErrInvalidInput = errors.New("invalid input")

var cypressDefaultFiles = []string{"cypress/e2e/**/*.cy.{js,jsx,ts,tsx}"}

// Options is what a split step asks for: By names the splitter, Files or ListCmd the specs, Command or Args what one shard runs, and
// Start and Default the time a shard takes to start and the time of a spec nothing is known about.
type Options struct {
	By      string
	Files   []string
	ListCmd string
	Command string
	Join    string
	Args    []string
	Start   time.Duration
	Timed   bool
	Default time.Duration
}

// ParseOptions reads the split options of a step split by by; a cypress step must have the run its args describe.
func ParseOptions(by string, run []string, given map[string][]string) (Options, error) {
	o := Options{By: by, Join: JoinSpace}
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
	if key == "files" {
		o.Files = vals
		return nil
	}
	if o.By == Cypress {
		if key != "args" {
			return refuse(fmt.Sprintf("the unknown cypress option %q", key), "cypress takes args, files, overhead and default")
		}
		o.Args = vals
		return nil
	}
	if key != "list" && key != "command" && key != "join" {
		return refuse(fmt.Sprintf("the unknown spec option %q", key), "spec takes files or list, command, join, overhead and default")
	}
	if len(vals) != 1 || strings.TrimSpace(vals[0]) == "" {
		return refuse(fmt.Sprintf("the option %s is not one value", key), fmt.Sprintf("give %s one text", key))
	}
	switch key {
	case "list":
		o.ListCmd = vals[0]
	case "command":
		o.Command = vals[0]
	default:
		o.Join = vals[0]
	}
	return nil
}

func (o *Options) generic() error {
	if o.Join != JoinSpace && o.Join != JoinComma {
		return refuse(fmt.Sprintf("the join %q", o.Join), "set join: space or join: comma")
	}
	if (len(o.Files) == 0) == (o.ListCmd == "") {
		return refuse("needs one of files and list", "set files: to the globs of the spec files, or list: to a command that prints one path per line")
	}
	if _, err := compileAll(o.Files); err != nil {
		return err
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
	return nil
}

func (o *Options) cypress(run []string) (Options, error) {
	component, err := checkCypressArgs(o.Args)
	if err != nil {
		return Options{}, err
	}
	want := strings.Join(slices.Concat([]string{cypressRun}, quoteAll(o.Args)), " ")
	if run != nil && (len(run) != 1 || strings.Join(strings.Fields(run[0]), " ") != want) {
		return Options{}, refuse("a run that does not match its split options", "set run: "+want+", so the plain run and the shards run Cypress with the same arguments")
	}
	if len(o.Files) == 0 {
		if component {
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

// ShardCommand is the shell line of one shard over specs: it runs the command, keeps its exit status and has self, the path of vtc,
// turn what the runner wrote into the results file $VTC_RESULTS.
func (o Options) ShardCommand(self string, specs []string) (string, error) {
	size := 0
	for _, s := range specs {
		size += len(s) + 1
	}
	if limit := o.limit(); size > limit {
		return "", refuse(fmt.Sprintf("%d spec paths of %d bytes for one shard, over the %d bytes a command line holds", len(specs), size, limit), "plan more shards")
	}
	names := map[string][]string{}
	if o.By == Cypress {
		names["files"] = o.Files
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return "", err
	}
	vtc := Quote(self) + " spec "
	command := strings.Replace(o.Command, resultsMark, `"$vtc_d"`, 1)
	switch {
	case o.By == Cypress:
		args, err := json.Marshal(append([]string{}, o.Args...))
		if err != nil {
			return "", err
		}
		command = `node -e "$(` + vtc + `cypress-driver)" -- "$vtc_d" ` + Quote(string(args)) + ` "$@"`
	case o.Join == JoinComma:
		command = strings.Replace(command, specsMark, `"$(IFS=,; printf %s "$*")"`, 1)
	default:
		command = strings.Replace(command, specsMark, `"$@"`, 1)
	}
	return "set -- " + strings.Join(quoteAll(specs), " ") + "; vtc_d=$(mktemp -d) || exit 1; (" + command + "\n); vtc_s=$?; " +
		vtc + "collect " + o.By + " " + Quote(string(encoded)) + ` "$vtc_d" "$@" > "$VTC_RESULTS" || vtc_s=1; rm -rf "$vtc_d"; exit "$vtc_s"`, nil
}

func (o Options) limit() int {
	if o.By == Cypress || o.Join == JoinComma {
		return maxWord
	}
	return maxWords
}

// WholeCommand is the shell line of the unsplit run: it asks self, the path of vtc, for the shard command of every listed spec and runs it.
func WholeCommand(by, self string, given map[string][]string) (string, error) {
	encoded, err := json.Marshal(given)
	if err != nil {
		return "", err
	}
	return "vtc_c=$(" + Quote(self) + " spec whole " + by + " " + Quote(string(encoded)) + `) || exit 1; eval "$vtc_c"`, nil
}
