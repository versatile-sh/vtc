package term

import "fmt"

// The interfaces a run can show: the stream of start and end lines, the interactive view, or auto, the view where it can run.
const (
	UIAuto   = "auto"
	UIStream = "stream"
	UITUI    = "tui"
)

// Request is what decides the interface: the --ui value and facts the caller read from the process.
type Request struct {
	UI        string
	StdinTTY  bool
	StdoutTTY bool
	Term      string
	CI        bool
	JSON      bool
}

// Choose returns the interface to use and, when tui was asked for by name but cannot run, one notice line saying why;
// auto takes tui where it can run and stream otherwise, without a notice.
func Choose(r Request) (string, string, error) {
	auto := false
	switch r.UI {
	case UIStream:
		return UIStream, "", nil
	case "", UIAuto:
		auto = true
	case UITUI:
	default:
		return "", "", fmt.Errorf("--ui must be %s, %s or %s, got %q", UIAuto, UITUI, UIStream, r.UI)
	}
	why := ""
	switch {
	case !Available:
		why = "this platform has no interactive interface"
	case r.JSON:
		why = "--json writes the report to stdout"
	case !r.StdinTTY || !r.StdoutTTY:
		why = "stdin and stdout must both be terminals"
	case r.Term == "" || r.Term == "dumb":
		why = "TERM is unset or dumb"
	case r.CI:
		why = "CI is set"
	default:
		return UITUI, "", nil
	}
	if auto {
		return UIStream, "", nil
	}
	return UIStream, "shinsoku: --ui=tui unavailable (" + why + "), using --ui=stream", nil
}

// Color says whether to paint: always, never, or auto (a terminal and NO_COLOR not set to a non-empty value).
func Color(value string, noColor, tty bool) (bool, error) {
	switch value {
	case "", "auto":
		return tty && !noColor, nil
	case "always":
		return true, nil
	case "never":
		return false, nil
	default:
		return false, fmt.Errorf("--color must be auto, always or never, got %q", value)
	}
}
