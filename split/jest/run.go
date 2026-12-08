package jest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Invocation is one Jest process of a shard: files run whole, or one file run under a name pattern.
type Invocation struct {
	Files   []string
	Pattern string
}

func alternation(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = regexp.QuoteMeta(n)
	}
	slices.Sort(quoted)
	return strings.Join(quoted, "|")
}

func namesPattern(names []string) string {
	return "^(?:" + alternation(names) + ")$"
}

func restPattern(others []string) string {
	return "^(?!(?:" + alternation(others) + ")$)"
}

// Invocations returns the Jest processes that run the shard: one for every whole file, then one per cut group.
func (s Shard) Invocations() []Invocation {
	var whole []string
	var cut []Invocation
	for _, u := range s.Units {
		if u.Pattern == "" {
			whole = append(whole, u.File)
			continue
		}
		cut = append(cut, Invocation{Files: []string{u.File}, Pattern: u.Pattern})
	}
	var out []Invocation
	if len(whole) > 0 {
		out = append(out, Invocation{Files: whole})
	}
	return append(out, cut...)
}

// Command returns the npx argv that runs the invocation and writes its --json report to outputFile.
// Files go through --runTestsByPath, last, so no flag can read them as values and none is matched as a regex.
func (inv Invocation) Command(outputFile string, args []string) ([]string, error) {
	if outputFile == "" || len(inv.Files) == 0 {
		return nil, fmt.Errorf("%w: an invocation needs files and an output file", ErrInvalidInput)
	}
	if err := checkArgs(args); err != nil {
		return nil, err
	}
	argv := []string{"npx", "jest", "--json", "--outputFile=" + outputFile}
	argv = append(argv, args...)
	if inv.Pattern != "" {
		argv = append(argv, "--testNamePattern="+inv.Pattern)
	}
	argv = append(argv, "--runTestsByPath")
	return append(argv, inv.Files...), nil
}

// Command returns the argv of invocation i of shard index, writing its report to outputFile.
func (p Plan) Command(index, i int, outputFile string) ([]string, error) {
	if index < 1 || index > len(p.Shards) {
		return nil, fmt.Errorf("%w: shard %d", ErrInvalidInput, index)
	}
	invs := p.Shards[index-1].Invocations()
	if i < 0 || i >= len(invs) {
		return nil, fmt.Errorf("%w: shard %d has %d invocations, not %d", ErrInvalidInput, index, len(invs), i)
	}
	return invs[i].Command(outputFile, p.Args)
}
