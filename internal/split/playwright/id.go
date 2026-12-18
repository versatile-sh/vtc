package playwright

import (
	"fmt"
	"os"
	"strings"

	"github.com/versatile-sh/vtc/internal/balance"
)

// Sep joins the project, the file:line location and the title path inside an ID.
const Sep = " › "

// ErrInvalidInput reports options, a report or a test id that cannot be used.
var ErrInvalidInput = balance.ErrInvalidInput

// ErrIncomplete reports an executed set that misses, repeats or adds a planned id.
var ErrIncomplete = balance.ErrIncomplete

// LevelFile keeps every test of one project file on the same shard.
const LevelFile = "file"

// LevelTest packs each test alone, so one file can land on several shards.
const LevelTest = "test"

// Test is one Playwright test. ID is "project › file:line › title path", whose title path joins each describe title and the test title with Sep.
// Group is the serial group it belongs to, or empty; Repeat is how often a run runs it, when more than once (repeatEach).
type Test struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Title   string `json:"title"`
	Group   string `json:"group,omitempty"`
	Repeat  int    `json:"repeat,omitempty"`

	unit       string
	apart      bool
	unlistable bool
	padded     bool
}

// ID builds "project › file:line › title path".
// Project and file must not contain Sep, the project must not contain brackets, and line must be positive.
func ID(project, file string, line int, titlePath string) (string, error) {
	switch {
	case strings.Contains(project, Sep) || strings.Contains(file, Sep):
		return "", fmt.Errorf("%w: project or file contains %q", ErrInvalidInput, Sep)
	case strings.ContainsAny(project, "[]\r\n") || strings.ContainsAny(file, "\r\n") || strings.ContainsAny(titlePath, "\r\n"):
		return "", fmt.Errorf("%w: newline or bracket in a test id", ErrInvalidInput)
	case file == "" || line < 1 || titlePath == "":
		return "", fmt.Errorf("%w: test needs a file, a positive line and a title", ErrInvalidInput)
	}
	return project + Sep + fmt.Sprintf("%s:%d", file, line) + Sep + titlePath, nil
}

func (t Test) unnamed() bool { return t.unlistable && !t.padded }

func (t Test) listLine() string {
	loc := fmt.Sprintf("%s:%d", t.File, t.Line)
	if t.Project == "" {
		return loc + Sep + t.Title
	}
	return "[" + t.Project + "]" + Sep + loc + Sep + t.Title
}

// WriteList writes one Playwright 1.56+ --test-list line per id: "[project] › file:line › title path".
// file:line is the JSON report location with no column; that line matches, and a column would be ignored.
func WriteList(path string, lines []string) error {
	var b strings.Builder
	for _, line := range lines {
		if strings.ContainsAny(line, "\r\n") {
			return fmt.Errorf("%w: test list line breaks", ErrInvalidInput)
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("write test list: %w", err)
	}
	return nil
}
