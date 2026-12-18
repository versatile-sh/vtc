package playwright

import (
	"fmt"
	"os"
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

// AddReportersInShell is AddReporters for the shell command of a step; folders the config's reporters write go to the step's temp folder unless
// has reports that the user set them.
func AddReportersInShell(command string, has func(name string) bool) string {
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
	for _, f := range reportFolders {
		if !has(f) {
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
