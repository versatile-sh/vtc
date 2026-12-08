// Package golist decodes the JSON the go tool prints for go list -json, go mod edit -json and go work edit -json.
package golist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Runner runs a command in a directory and returns its standard output; splitter/gotest.CLI implements it.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// Module is the module a package belongs to; Main is true for the main module and every workspace module.
type Module struct {
	Path    string
	Version string
	Dir     string
	GoMod   string
	Main    bool
	Replace *Module
}

// Local reports whether the module is a main module or replaced by a directory on disk.
func (m *Module) Local() bool {
	return m != nil && (m.Main || (m.Replace != nil && m.Replace.Version == ""))
}

// Package is one entry of go list -json: its identity, its imports and every file the go tool names for it.
type Package struct {
	ImportPath        string
	Name              string
	Dir               string
	ForTest           string
	Standard          bool
	DepOnly           bool
	Module            *Module
	Imports           []string
	Deps              []string
	GoFiles           []string
	CgoFiles          []string
	CFiles            []string
	CXXFiles          []string
	MFiles            []string
	HFiles            []string
	FFiles            []string
	SFiles            []string
	SwigFiles         []string
	SwigCXXFiles      []string
	SysoFiles         []string
	EmbedFiles        []string
	IgnoredGoFiles    []string
	IgnoredOtherFiles []string
	TestGoFiles       []string
	XTestGoFiles      []string
	TestEmbedFiles    []string
	XTestEmbedFiles   []string
}

// Bare returns the import path without the test variant suffix: "p [p.test]" and "p_test [p.test]" give p and p_test.
func Bare(importPath string) string {
	p, _, _ := strings.Cut(importPath, " ")
	return p
}

// BuildFiles returns the files, relative to Dir, that building the package reads on any platform.
func (p Package) BuildFiles() []string {
	var out []string
	for _, set := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
		p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles, p.IgnoredGoFiles, p.IgnoredOtherFiles} {
		out = append(out, set...)
	}
	return out
}

// TestFiles returns the files, relative to Dir, that testing the package reads beyond BuildFiles.
func (p Package) TestFiles() []string {
	var out []string
	for _, set := range [][]string{p.TestGoFiles, p.XTestGoFiles, p.TestEmbedFiles, p.XTestEmbedFiles} {
		out = append(out, set...)
	}
	return out
}

// Decode reads the stream of JSON objects go list -json prints.
func Decode(data []byte) ([]Package, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var out []Package
	for {
		var p Package
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode go list -json: %w", err)
		}
		out = append(out, p)
	}
}

// List runs go list -json with args in dir and decodes the packages.
func List(ctx context.Context, r Runner, dir string, args ...string) ([]Package, error) {
	out, err := r.Run(ctx, dir, "go", append([]string{"list", "-json"}, args...)...)
	if err != nil {
		return nil, err
	}
	return Decode(out)
}

// ModPath is a module path with an optional version, as go mod edit -json and go work edit -json print it.
type ModPath struct {
	Path    string
	Version string
}

// Replace is one replace directive; New.Version is empty when it points to a directory.
type Replace struct {
	Old ModPath
	New ModPath
}

// GoMod is what go mod edit -json prints for a go.mod.
type GoMod struct {
	Module  ModPath
	Replace []Replace
}

// Use is one use directive of a go.work.
type Use struct {
	DiskPath string
}

// GoWork is what go work edit -json prints for a go.work.
type GoWork struct {
	Use     []Use
	Replace []Replace
}

// ReadGoMod parses the go.mod at path with go mod edit -json, which needs no network.
func ReadGoMod(ctx context.Context, r Runner, dir, path string) (GoMod, error) {
	var m GoMod
	out, err := r.Run(ctx, dir, "go", "mod", "edit", "-json", path)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return m, fmt.Errorf("decode go mod edit -json %s: %w", path, err)
	}
	return m, nil
}

// ReadGoWork parses the go.work at path with go work edit -json.
func ReadGoWork(ctx context.Context, r Runner, dir, path string) (GoWork, error) {
	var w GoWork
	out, err := r.Run(ctx, dir, "go", "work", "edit", "-json", path)
	if err != nil {
		return w, err
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return w, fmt.Errorf("decode go work edit -json %s: %w", path, err)
	}
	return w, nil
}

// Env returns the values of the named go env variables, in order.
func Env(ctx context.Context, r Runner, dir string, names ...string) ([]string, error) {
	out, err := r.Run(ctx, dir, "go", append([]string{"env", "-json"}, names...)...)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	if err := json.Unmarshal(out, &values); err != nil {
		return nil, fmt.Errorf("decode go env -json: %w", err)
	}
	vals := make([]string, len(names))
	for i, n := range names {
		vals[i] = values[n]
	}
	return vals, nil
}

// Imports lists patterns in dir with go list -deps -json and returns the local packages the patterns match and the
// import edges between every local package of their closure; local means main, workspace or replaced by a directory.
func Imports(ctx context.Context, r Runner, dir string, patterns []string) ([]string, map[string][]string, error) {
	pkgs, err := List(ctx, r, dir, append([]string{"-deps"}, patterns...)...)
	if err != nil {
		return nil, nil, err
	}
	local := map[string]bool{}
	for _, p := range pkgs {
		if !p.Standard && p.Module.Local() {
			local[p.ImportPath] = true
		}
	}
	var roots []string
	edges := map[string][]string{}
	for _, p := range pkgs {
		if !local[p.ImportPath] {
			continue
		}
		if !p.DepOnly {
			roots = append(roots, p.ImportPath)
		}
		edges[p.ImportPath] = nil
		for _, q := range p.Imports {
			if local[q] {
				edges[p.ImportPath] = append(edges[p.ImportPath], q)
			}
		}
	}
	return roots, edges, nil
}
