package flaky

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
)

type checker struct {
	root     string
	flags    []string
	repeats  int
	now      func() time.Time
	runner   Runner
	env      []string
	deadline time.Time
	cancel   context.CancelFunc

	mu    sync.Mutex
	items []Item
	err   error
}

func (c *checker) run(ctx context.Context, groups [][]job, parallel int) error {
	if parallel < 1 {
		parallel = 1
	}
	if parallel > len(groups) {
		parallel = len(groups)
	}
	next := 0
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if next >= len(groups) {
					mu.Unlock()
					return
				}
				g := groups[next]
				next++
				mu.Unlock()
				for _, j := range g {
					c.add(c.recheckOne(ctx, j))
				}
			}
		}()
	}
	wg.Wait()
	return c.failedErr()
}

func (c *checker) recheckOne(ctx context.Context, j job) Item {
	item := Item{Package: j.pkg, Name: j.name}
	pattern, err := anchored(j.name)
	if err != nil {
		item.Label = LabelFailing
		item.Reason = err.Error()
		return item
	}
	var passed, failed, runs int
	for runs < c.repeats {
		if why, stop := c.stopped(ctx); stop {
			item.Label = LabelNotRechecked
			item.Passed, item.Failed, item.Runs = passed, failed, runs
			item.Reason = why
			return item
		}
		stdout, err := c.runner.Run(ctx, c.root, testArgs(c.flags, pattern, j.pkg), c.env)
		if hard(err) {
			c.fail(err)
			item.Label = LabelNotRechecked
			item.Passed, item.Failed, item.Runs = passed, failed, runs
			item.Reason = err.Error()
			return item
		}
		if cancelled(err) {
			item.Label = LabelNotRechecked
			item.Passed, item.Failed, item.Runs = passed, failed, runs
			item.Reason = "cancelled"
			return item
		}
		kind, reason := judge(stdout, err)
		runs++
		switch kind {
		case outcomePass:
			passed++
		case outcomeBuild, outcomePanic:
			item.Label = LabelFailing
			item.Reason = reason
			item.Passed, item.Failed, item.Runs = passed, failed+1, runs
			return item
		default:
			failed++
		}
	}
	item.Passed, item.Failed, item.Runs = passed, failed, runs
	item.Label = classify(passed, failed, runs)
	return item
}

func (c *checker) stopped(ctx context.Context) (string, bool) {
	if ctx.Err() != nil {
		return "cancelled", true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.now().Before(c.deadline) {
		return "time budget", true
	}
	return "", false
}

func (c *checker) add(it Item) {
	c.mu.Lock()
	c.items = append(c.items, it)
	c.mu.Unlock()
}

func (c *checker) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.cancel()
}

func (c *checker) failedErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

type outcome int

const (
	outcomeFail outcome = iota
	outcomePass
	outcomeBuild
	outcomePanic
)

func judge(stdout []byte, err error) (outcome, string) {
	events, _ := readEvents(bytes.NewReader(stdout))
	if reason, ok := judgeBuild(events); ok {
		return outcomeBuild, reason
	}
	if reason, ok := judgePanic(events, stdout); ok {
		return outcomePanic, reason
	}
	if topResult(events) == "pass" && err == nil && packageResult(events) == "pass" {
		return outcomePass, ""
	}
	return outcomeFail, ""
}

func packageResult(events []testEvent) string {
	var result string
	for _, e := range events {
		if e.Test == "" && (e.Action == "pass" || e.Action == "fail" || e.Action == "skip") {
			result = e.Action
		}
	}
	return result
}

func judgeBuild(events []testEvent) (string, bool) {
	var details []string
	var failedBuild string
	var saw bool
	for _, e := range events {
		if e.Action == "build-output" {
			for _, line := range strings.Split(e.Output, "\n") {
				line = strings.TrimSpace(line)
				if strings.Contains(line, ".go:") {
					details = append(details, line)
				}
			}
		}
		if e.Action == "build-fail" || e.FailedBuild != "" || strings.Contains(e.Output, "[build failed]") {
			saw = true
			if e.FailedBuild != "" {
				failedBuild = e.FailedBuild
			}
		}
	}
	if !saw {
		return "", false
	}
	return buildReason(failedBuild, details), true
}

func judgePanic(events []testEvent, raw []byte) (string, bool) {
	line := firstPanic(events, raw)
	if line == "" {
		return "", false
	}
	if bytes.Contains(raw, []byte("[recovered]")) || outputsContain(events, "[recovered]") {
		return "", false
	}
	if topResult(events) != "" {
		return "", false
	}
	return line, true
}

func firstPanic(events []testEvent, raw []byte) string {
	for _, e := range events {
		if line := panicLineFrom(e.Output); line != "" {
			return line
		}
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) {
			continue
		}
		if p := panicLineFrom(string(line)); p != "" {
			return p
		}
	}
	return ""
}

func outputsContain(events []testEvent, needle string) bool {
	for _, e := range events {
		if strings.Contains(e.Output, needle) {
			return true
		}
	}
	return false
}

func topResult(events []testEvent) string {
	var result string
	for _, e := range events {
		if e.Test == "" || strings.Contains(e.Test, "/") {
			continue
		}
		if e.Action == "pass" || e.Action == "fail" || e.Action == "skip" {
			result = e.Action
		}
	}
	return result
}

func classify(passed, failed, runs int) string {
	if runs == 0 {
		return LabelNotRechecked
	}
	if passed == runs {
		return LabelPassesAlone
	}
	if passed > 0 && failed > 0 {
		return LabelFlaky
	}
	return LabelFailing
}

func anchored(name string) (string, error) {
	if name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("flaky: test name %q is not top-level", name)
	}
	return "^" + regexp.QuoteMeta(name) + "$", nil
}

func testArgs(flags []string, pattern, pkg string) []string {
	args := make([]string, 0, len(flags)+6)
	args = append(args, "test")
	args = append(args, dropOwned(flags)...)
	args = append(args, "-json", "-count=1", "-run", pattern, pkg)
	return args
}

func dropOwned(flags []string) []string {
	var out []string
	for i := 0; i < len(flags); i++ {
		name, _, hasValue := strings.Cut(flags[i], "=")
		drop, takes := ownedFlag(name)
		if !drop {
			out = append(out, flags[i])
			continue
		}
		if takes && !hasValue && i+1 < len(flags) && !strings.HasPrefix(flags[i+1], "-") {
			i++
		}
	}
	return out
}

func ownedFlag(name string) (drop bool, takesValue bool) {
	switch name {
	case "-json", "--json":
		return true, false
	case "-count", "--count", "-test.count", "-run", "--run", "-test.run":
		return true, true
	default:
		return false, false
	}
}

func hard(err error) bool {
	if err == nil || cancelled(err) {
		return false
	}
	var exitErr *exec.ExitError
	return !errors.As(err, &exitErr)
}

func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

type commandRunner struct{}

func (commandRunner) Run(ctx context.Context, dir string, args []string, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	return trace.CombinedOutput(ctx, cmd)
}

func groupsOf(jobs []job) [][]job {
	slices.SortFunc(jobs, func(a, b job) int {
		if a.pkg != b.pkg {
			return strings.Compare(a.pkg, b.pkg)
		}
		return strings.Compare(a.name, b.name)
	})
	var out [][]job
	for _, j := range jobs {
		n := len(out)
		if n == 0 || out[n-1][0].pkg != j.pkg {
			out = append(out, []job{j})
			continue
		}
		out[n-1] = append(out[n-1], j)
	}
	return out
}
