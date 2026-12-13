package playwright

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ShardInput is one shard's JSON report, how long the shard took and the exit status of its Playwright process.
type ShardInput struct {
	Name     string
	Report   []byte
	Wall     time.Duration
	ExitCode int
}

// ShardSummary is one shard's row of a Summary.
type ShardSummary struct {
	Name     string
	Tests    int
	Failed   int
	Wall     time.Duration
	ExitCode int
}

// Summary merges the JSON reports of every shard: counts by outcome, a row per shard and the failures worth reading.
type Summary struct {
	Shards    []ShardSummary
	Results   []Result
	Passed    int
	Failed    int
	Flaky     int
	Skipped   int
	DidNotRun int
	Errors    []string
}

// Summarize reads every shard's report. A test retried and passed counts once, as flaky.
func Summarize(in []ShardInput) (Summary, error) {
	var s Summary
	for _, sh := range in {
		rep, err := ReadReport(sh.Report)
		if err != nil {
			return Summary{}, fmt.Errorf("shard %s: %w", sh.Name, err)
		}
		row := ShardSummary{Name: sh.Name, Tests: len(rep.Results), Wall: sh.Wall, ExitCode: sh.ExitCode}
		for _, r := range rep.Results {
			switch r.Outcome {
			case OutcomePassed:
				s.Passed++
			case OutcomeFlaky:
				s.Flaky++
			case OutcomeSkipped:
				s.Skipped++
			case OutcomeDidNotRun:
				s.DidNotRun++
			default:
				s.Failed++
				row.Failed++
			}
		}
		s.Results = append(s.Results, rep.Results...)
		for _, e := range rep.Errors {
			s.Errors = append(s.Errors, fmt.Sprintf("shard %s: %s", sh.Name, firstLine(e)))
		}
		s.Shards = append(s.Shards, row)
	}
	slices.SortFunc(s.Results, func(a, b Result) int { return strings.Compare(a.ID, b.ID) })
	return s, nil
}

// OK reports whether every shard exited 0 and no test failed or went unexecuted.
func (s Summary) OK() bool {
	if s.Failed > 0 || s.DidNotRun > 0 || len(s.Errors) > 0 {
		return false
	}
	return !slices.ContainsFunc(s.Shards, func(r ShardSummary) bool { return r.ExitCode != 0 })
}

// Markdown renders the summary for a CI job page. complete is the result of the completeness check; nil means every listed test ran once.
func (s Summary) Markdown(complete error) string {
	var b strings.Builder
	verdict := "PASS"
	if !s.OK() || complete != nil {
		verdict = "FAIL"
	}
	total := s.Passed + s.Flaky + s.Failed + s.Skipped + s.DidNotRun
	fmt.Fprintf(&b, "### Playwright: %s\n\n", verdict)
	fmt.Fprintf(&b, "%d tests: %d passed, %d flaky, %d failed, %d skipped, %d did not run.\n\n", total, s.Passed, s.Flaky, s.Failed, s.Skipped, s.DidNotRun)
	if complete == nil {
		b.WriteString("Completeness: every listed test ran exactly once.\n\n")
	} else {
		fmt.Fprintf(&b, "Completeness: FAILED. %s\n\n", complete)
	}
	b.WriteString("| shard | tests | failed | wall | exit |\n| --- | ---: | ---: | ---: | ---: |\n")
	for _, r := range s.Shards {
		fmt.Fprintf(&b, "| %s | %d | %d | %s | %d |\n", r.Name, r.Tests, r.Failed, r.Wall.Round(time.Second), r.ExitCode)
	}
	b.WriteByte('\n')
	list := func(title string, keep func(Result) bool, detail bool) {
		var rows []string
		for _, r := range s.Results {
			if !keep(r) {
				continue
			}
			row := fmt.Sprintf("- %s", r.ID)
			if detail && len(r.Messages) > 0 {
				row += ": " + firstLine(r.Messages[len(r.Messages)-1])
			}
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			fmt.Fprintf(&b, "%s\n\n%s\n\n", title, strings.Join(rows, "\n"))
		}
	}
	list("Failed:", func(r Result) bool { return r.Outcome == OutcomeFailed }, true)
	list("Did not run:", func(r Result) bool { return r.Outcome == OutcomeDidNotRun }, false)
	list("Flaky (failed, then passed on retry):", func(r Result) bool { return r.Outcome == OutcomeFlaky }, false)
	if len(s.Errors) > 0 {
		fmt.Fprintf(&b, "Errors outside tests:\n\n- %s\n\n", strings.Join(s.Errors, "\n- "))
	}
	return b.String()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
