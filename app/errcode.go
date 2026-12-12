package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
)

// ErrorCode names a class of user-facing error; a released code never changes its meaning.
type ErrorCode string

const (
	codeUnknownCommand   ErrorCode = "VTC-E001"
	codeBadFlag          ErrorCode = "VTC-E002"
	codeUsage            ErrorCode = "VTC-E003"
	codeNoConfig         ErrorCode = "VTC-E010"
	codeInvalid          ErrorCode = "VTC-E011"
	codeGate             ErrorCode = "VTC-E012"
	codeRunnerConfig     ErrorCode = "VTC-E013"
	codeUnknownTarget    ErrorCode = "VTC-E014"
	codeNoRun            ErrorCode = "VTC-E020"
	codeUnfinished       ErrorCode = "VTC-E021"
	codeShardRefused     ErrorCode = "VTC-E030"
	codeSelectionRefused ErrorCode = "VTC-E031"
	codeInterrupted      ErrorCode = "VTC-E040"
	codeInternal         ErrorCode = "VTC-E099"
)

const errorSchema = "shinsoku.error/1"

var codePattern = regexp.MustCompile(`^VTC-E\d{3}$`)

type errorClass struct {
	Code  ErrorCode `json:"code"`
	Exit  int       `json:"exit"`
	Cause string    `json:"cause"`
	Fix   string    `json:"fix"`
}

var errorCatalog = []errorClass{
	{codeUnknownCommand, ExitUsage, "the first word is not a shinsoku command", "run shinsoku --help for the list of commands"},
	{codeBadFlag, ExitUsage, "a flag is unknown, misspelled or missing its value", "run shinsoku help <command> for the flags of the command"},
	{codeUsage, ExitUsage, "the arguments or flag values do not fit the command", "read the message, then shinsoku help <command>"},
	{codeNoConfig, ExitUsage, "the project has no shinsoku.yml in the folder shinsoku runs in", "run shinsoku init, or pass --cwd <dir> of the project"},
	{codeInvalid, ExitUsage, "shinsoku.yml breaks a rule, or a revision such as --base or --since does not exist", "fix the place the message names, then run shinsoku ls"},
	{codeGate, ExitUsage, "the gate is not named in shinsoku.yml, or several gates exist and none is called check", "pass --gate with one of the gates the message lists"},
	{codeRunnerConfig, ExitUsage, "the folder holds the configuration of the task runner, which shinsoku does not read", "write the gate in shinsoku.yml"},
	{codeUnknownTarget, ExitUsage, "no task, step, package, error code or JSON document has the name given", "run shinsoku ls, shinsoku ls --packages or shinsoku schema for the names"},
	{codeNoRun, ExitUsage, "no run, or no run of the name given, is recorded under .shinsoku/runs", "run shinsoku run first, or name a run the store holds"},
	{codeUnfinished, ExitUsage, "the run is still running, or was stopped before it wrote its result", "wait for it, or start a new run"},
	{codeShardRefused, ExitUsage, "this machine does not match the plan: another tree, Go, GOFLAGS or shinsoku", "check out the planned commit and pin the same tools on every job"},
	{codeSelectionRefused, ExitUsage, "a selection file for plan --select-from is refused: another schema major, task, splitter or commit, or a unit or test the listing does not hold", "make the selector write a vtc.selection/1 document for this task, splitter and commit, naming only listed units and tests"},
	{codeInterrupted, ExitUsage, "shinsoku was interrupted before it finished", "run the command again"},
	{codeInternal, ExitUsage, "an error with no code of its own: a file, git or tool failure the message names", "fix the cause the message names; if it persists, report it with the message"},
}

func errorClassOf(code ErrorCode) (errorClass, bool) {
	for _, c := range errorCatalog {
		if c.Code == code {
			return c, true
		}
	}
	return errorClass{}, false
}

type codedError struct {
	code   ErrorCode
	err    error
	public string
}

func (e codedError) Error() string { return e.err.Error() }

func (e codedError) Unwrap() error { return e.err }

func coded(code ErrorCode, err error) error {
	return codedError{code: code, err: err}
}

func codedUsage(code ErrorCode, msg string) error {
	return coded(code, badUsage(msg))
}

func codeOf(err error) ErrorCode {
	var c codedError
	var u usageError
	switch {
	case errors.As(err, &c):
		return c.code
	case errors.Is(err, context.Canceled):
		return codeInterrupted
	case errors.Is(err, port.ErrNotFound):
		return codeNoRun
	case errors.Is(err, port.ErrInvalid):
		return codeInvalid
	case errors.As(err, &u):
		return codeUsage
	default:
		return codeInternal
	}
}

type errorDoc struct {
	Schema  string    `json:"schema"`
	Code    ErrorCode `json:"code"`
	Exit    int       `json:"exit"`
	Message string    `json:"message"`
	Cause   string    `json:"cause"`
	Fix     string    `json:"fix"`
}

func writeErrorJSON(w io.Writer, err error) {
	class, _ := errorClassOf(codeOf(err))
	msg := err.Error()
	var u usageError
	var c codedError
	switch {
	case errors.As(err, &c) && c.public != "":
		msg = c.public
	case errors.As(err, &u):
		msg = u.msg
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(errorDoc{Schema: errorSchema, Code: class.Code, Exit: class.Exit, Message: msg, Cause: class.Cause, Fix: class.Fix})
}

func wantsJSON(args []string) bool {
	on := false
	for _, a := range args {
		if a == "--" {
			break
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || name != "json" {
			continue
		}
		if !hasValue {
			on = true
			continue
		}
		b, err := strconv.ParseBool(value)
		on = err == nil && b
	}
	return on
}
