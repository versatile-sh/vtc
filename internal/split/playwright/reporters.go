package playwright

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var builtInReporters = []string{"list", "line", "dot", "json", "junit", "null", "github", "html", "blob", "markdown", "failures", "perfetto", "coverage"}

var reportFolders = []string{"PLAYWRIGHT_HTML_OUTPUT_DIR", "PLAYWRIGHT_BLOB_OUTPUT_DIR"}

// KeepsReporters reports whether this Playwright can run the reporters of the config beside vtc's own (--add-reporter, from 1.63).
func KeepsReporters(version string) bool { return AtLeast(version, 1, 63) }

// LostReporter is the error of a suite whose config has a reporter of its own that a shard would drop, since a reporter can fail a run that every
// test passed; nil when the shards keep it or there is none.
func (l Listing) LostReporter(version string) error {
	if KeepsReporters(version) {
		return nil
	}
	if l.unread {
		return fmt.Errorf("%w: the reporters of the config could not be read, and before Playwright 1.63 a shard drops one that may fail the run (fix: update Playwright to 1.63)", ErrInvalidInput)
	}
	for _, r := range l.Reporters {
		if !slices.Contains(builtInReporters, r) {
			return fmt.Errorf("%w: the config has a reporter of its own (%s), which may fail a run and which a shard cannot keep before Playwright 1.63 (fix: update Playwright to 1.63, or leave the reporter out of the config in CI and run its check on the merged reports)", ErrInvalidInput, r)
		}
	}
	return nil
}

// AddReporters turns the --reporter of argv, which replaces the reporters of the config, into --add-reporter, which keeps them; the terminal is
// left to the config's own.
func AddReporters(argv []string) []string {
	out := slices.Clone(argv)
	for i, a := range out {
		if names, ok := strings.CutPrefix(a, "--reporter="); ok {
			out[i] = "--add-reporter=" + withoutLine(names)
		}
	}
	return out
}

// ReportFile is a file a reporter of the config writes: an HTML page, JUnit or JSON.
type ReportFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// ReportPaths returns the files of l's Reports.
func (l Listing) ReportPaths() []string {
	out := make([]string, len(l.Reports))
	for i, r := range l.Reports {
		out[i] = r.Path
	}
	return out
}

// RemoveReports removes the files of l's Reports that an earlier run left.
func (l Listing) RemoveReports() error {
	for _, r := range l.Reports {
		if err := os.Remove(r.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ReportPath returns the file the reporter name of the config writes, if any.
func (l Listing) ReportPath(name string) string {
	for _, r := range l.Reports {
		if r.Name == name {
			return r.Path
		}
	}
	return ""
}

// WriteReport writes data to the file the reporter name of the config writes.
func (l Listing) WriteReport(name string, data []byte) error {
	to := filepath.Clean(l.ReportPath(name))
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o600)
}

// ReportNote says that no report is left at the places the config names, and where is what to use instead; empty when the config names none.
func (l Listing) ReportNote(where string) string {
	var names []string
	for _, r := range l.Reports {
		if !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "the " + strings.Join(names, " and ") + " report of the config is not written: " + where
}

// AddReportersInShell is AddReporters for the shell command of a step. In a split, what the config's HTML, blob and JUnit reporters write goes to
// the step's temp folder, since each shard would leave its own part at one place.
func AddReportersInShell(command string, split bool) string {
	before, after, ok := strings.Cut(command, " --reporter=")
	if !ok {
		return command
	}
	names, rest, _ := strings.Cut(after, " ")
	end, closed := strings.CutSuffix(names, ";")
	names = withoutLine(end)
	if closed {
		names += ";"
	}
	if split {
		for _, f := range append([]string{"PLAYWRIGHT_JUNIT_OUTPUT_FILE"}, reportFolders...) {
			before = strings.Replace(before, "PLAYWRIGHT_JSON_OUTPUT_FILE=", f+`="$TMPDIR/`+strings.ToLower(f)+`" PLAYWRIGHT_JSON_OUTPUT_FILE=`, 1)
		}
	}
	return strings.TrimRight(before+" --add-reporter="+names+" "+rest, " ")
}

func withoutLine(names string) string {
	return strings.Join(slices.DeleteFunc(strings.Split(names, ","), func(n string) bool { return n == "line" }), ",")
}

// ReportFolders sends what the config's HTML and blob reporters write to dir, so shards of one checkout neither mix it nor change the tree the
// plan was made for; folders the user set stay, and nil, the environment of this process, stays nil.
func ReportFolders(environ []string, dir string) []string {
	if environ == nil {
		return nil
	}
	out := slices.Clone(environ)
	for _, f := range reportFolders {
		if _, set := lookEnv(environ, f); !set {
			out = append(out, f+"="+dir+string(os.PathSeparator)+strings.ToLower(f))
		}
	}
	return out
}
