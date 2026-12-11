package gotest

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/versatile-sh/shinsoku/port"
)

// VxtestProgram is the base name of the only wrapper a shard on another machine may run, as vxtest -all.
const VxtestProgram = "vxtest"

// CIWrapper returns the program and own words of a step wrapper command that a shard can run, or nil for go test. Only
// vxtest -all qualifies: it tests exactly the packages it is given and prints go test -json events, cached results
// included; any other wrapper may select packages shinsoku cannot follow, and is refused.
func CIWrapper(step port.Step) ([]string, error) {
	o, _, err := parseOptions(step)
	if err != nil {
		return nil, err
	}
	if !o.wrapper {
		return nil, nil
	}
	fields := templateFields(o.template)
	words := fields[:slices.IndexFunc(fields, isPlaceholder)]
	if i := slices.Index(words, "--"); i >= 0 {
		words = words[:i]
	}
	const fix = "write it as vxtest -all {packages} -- {flags}, or run go test directly"
	switch {
	case len(words) == 0 || filepath.Base(words[0]) != VxtestProgram:
		return nil, invalid(step.ID, "runs a wrapper command, whose package selection shinsoku cannot follow across machines", fix)
	case len(words) != 2 || (words[1] != "-all" && words[1] != "--all"):
		return nil, invalid(step.ID, fmt.Sprintf("runs %s without exactly -all before {packages}, so it may select packages shinsoku cannot follow across machines", words[0]), fix)
	}
	return words, nil
}
