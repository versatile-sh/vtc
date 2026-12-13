package flaky

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type testEvent struct {
	Action      string
	Package     string
	ImportPath  string
	Test        string
	Output      string
	FailedBuild string
}

type job struct {
	pkg  string
	name string
}

func readEvents(r io.Reader) ([]testEvent, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var events []testEvent
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var e testEvent
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("flaky: parse test json: %w", err)
		}
		events = append(events, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("flaky: read test json: %w", err)
	}
	return events, nil
}

type testID struct {
	pkg  string
	name string
}

func collect(events []testEvent) ([]job, []Item, bool) {
	var order []testID
	state := map[testID]string{}
	seen := map[testID]bool{}
	started := map[testID]bool{}
	killed := map[testID]string{}
	builds := map[string]string{}
	var buildOrder []string
	var buildDetails []string
	pkgFail := map[string]string{}
	var failed bool

	note := func(pkg, name string) testID {
		k := testID{pkg, name}
		if !seen[k] {
			seen[k] = true
			order = append(order, k)
		}
		return k
	}
	for _, e := range events {
		switch e.Action {
		case "build-output":
			for _, line := range strings.Split(e.Output, "\n") {
				line = strings.TrimSpace(line)
				if strings.Contains(line, ".go:") {
					buildDetails = append(buildDetails, line)
				}
			}
			continue
		case "build-fail":
			failed = true
			continue
		}
		pkg := e.Package
		if pkg == "" {
			pkg = importPkg(e.ImportPath)
		}
		if pkg == "" {
			continue
		}
		if e.FailedBuild != "" || (e.Test == "" && strings.Contains(e.Output, "[build failed]")) {
			failed = true
			if _, ok := builds[pkg]; !ok {
				buildOrder = append(buildOrder, pkg)
				builds[pkg] = buildReason(e.FailedBuild, buildDetails)
			}
			continue
		}
		if e.Test == "" {
			if e.Action == "fail" {
				failed = true
				if _, ok := pkgFail[pkg]; !ok {
					pkgFail[pkg] = packageFailReason(e.Output)
				}
			}
			continue
		}
		top, _, sub := strings.Cut(e.Test, "/")
		k := note(pkg, top)
		if e.Action == "output" {
			if line := panicLineFrom(e.Output); line != "" && !strings.Contains(e.Output, "[recovered]") {
				killed[k] = line
			}
		}
		if sub {
			if e.Action == "fail" {
				state[k] = "fail"
			}
			continue
		}
		if e.Action == "run" {
			started[k] = true
		}
		if e.Action == "pass" || e.Action == "fail" || e.Action == "skip" {
			if e.Action == "fail" || state[k] != "fail" {
				state[k] = e.Action
			}
		}
	}

	var jobs []job
	for _, k := range order {
		unfinished := state[k] == "" && (killed[k] != "" || (started[k] && pkgFail[k.pkg] != ""))
		if state[k] != "fail" && !unfinished {
			continue
		}
		state[k] = "fail"
		failed = true
		jobs = append(jobs, job(k))
	}
	var extras []Item
	detail := ""
	if len(buildDetails) > 0 {
		detail = buildDetails[0]
	}
	for _, pkg := range buildOrder {
		reason := builds[pkg]
		if detail != "" && !strings.Contains(reason, ".go:") {
			reason = "build failed: " + detail
		}
		extras = append(extras, Item{Package: pkg, Label: LabelFailing, Reason: reason})
	}
	for pkg, reason := range pkgFail {
		if _, ok := builds[pkg]; ok {
			continue
		}
		if packageHasFailedTest(order, state, pkg) {
			continue
		}
		extras = append(extras, Item{Package: pkg, Label: LabelFailing, Reason: reason})
	}
	return jobs, extras, failed
}

func packageHasFailedTest(order []testID, state map[testID]string, pkg string) bool {
	for _, k := range order {
		if k.pkg == pkg && state[k] == "fail" {
			return true
		}
	}
	return false
}

func importPkg(importPath string) string {
	if i := strings.Index(importPath, " ["); i >= 0 {
		return importPath[:i]
	}
	return importPath
}

func buildReason(failedBuild string, details []string) string {
	if len(details) > 0 {
		return "build failed: " + details[0]
	}
	failedBuild = oneLine(failedBuild)
	if failedBuild == "" {
		return "build failed"
	}
	return "build failed: " + failedBuild
}

func packageFailReason(output string) string {
	if line := panicLineFrom(output); line != "" && !strings.Contains(output, "[recovered]") {
		return line
	}
	return "package failed"
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

func panicLineFrom(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		i := strings.Index(line, "panic:")
		if i < 0 {
			continue
		}
		line = line[i:]
		if len(line) > 180 {
			line = line[:180]
		}
		return line
	}
	return ""
}
