package gocache

import (
	"encoding/json"
	"errors"
	"io"
)

type action struct {
	Mode     string
	Package  string
	ActionID string
}

// Links reads the action graph a go test call wrote with -debug-actiongraph: every package it ran tests for, with the
// action ID of the link of its test binary, which keys go test's cache ("" for a package without test files).
func Links(graph io.Reader) (map[string]string, error) {
	var actions []action
	if err := json.NewDecoder(graph).Decode(&actions); err != nil {
		return nil, err
	}
	link := map[string]string{}
	for _, a := range actions {
		if a.Mode == "link" {
			link[a.Package] = a.ActionID
		}
	}
	out := map[string]string{}
	for _, a := range actions {
		if a.Mode != "test run" || a.Package == "" {
			continue
		}
		id, ok := link[a.Package+".test"]
		if ok && id == "" {
			return nil, errors.New("the action graph has a test binary link without an action ID")
		}
		out[a.Package] = id
	}
	if len(out) == 0 {
		return nil, errors.New("the action graph runs no test")
	}
	return out, nil
}
