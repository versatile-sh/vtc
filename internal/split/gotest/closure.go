package gotest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// Module is the module a listed package belongs to; Replace, when set, is where its code comes from.
type Module struct {
	Path    string
	Version string
	Main    bool
	Dir     string
	GoMod   string
	Replace *Module
}

// Package is one package of a dependency closure: where it is, go list's Root (Tree), its files, tests, C tools and module.
// TestMain marks the main package go test generates from the test files, whose files are derived.
type Package struct {
	ImportPath string
	Dir        string
	Root       string
	Tree       string
	Standard   bool
	TestMain   bool
	Tests      bool
	CgoTools   []string
	Module     *Module
	Files      []string
	Deps       []string
}

// ClosureJSON is the -json flag of Closure's go list -deps -test: only the fields it decodes, so go skips its staleness build.
const ClosureJSON = AffectedJSON + ",Root,CgoPkgConfig,Module,IgnoredGoFiles,IgnoredOtherFiles"

type closurePackage struct {
	listedPackage
	Root              string
	CgoPkgConfig      []string
	Module            *Module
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
	IgnoredGoFiles    []string
	IgnoredOtherFiles []string
	TestGoFiles       []string
	XTestGoFiles      []string
}

// Closure is the output of go list -deps -test for some patterns: every package, its test variants and its dependencies.
type Closure struct {
	packages []Package
	byPath   map[string]int
}

// Closure lists patterns in dir with go list -deps -test and ClosureJSON; any listing error is returned, never a partial closure.
func (g *Go) Closure(ctx context.Context, dir string, patterns []string) (Closure, error) {
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list", "-deps", "-test", ClosureJSON}, orAll(patterns)...)...)
	if err != nil {
		return Closure{}, fmt.Errorf("go list -deps -test: %w", err)
	}
	return decodeClosure(out)
}

func decodeClosure(data []byte) (Closure, error) {
	listed, err := decodeAll[closurePackage](data)
	if err != nil {
		return Closure{}, fmt.Errorf("go list output unreadable: %w", err)
	}
	c := Closure{byPath: map[string]int{}}
	for _, p := range listed {
		pkg := Package{ImportPath: p.ImportPath, Dir: p.Dir, Root: rootOf(p.listedPackage), Tree: p.Root, Standard: p.Standard, Module: p.Module, Deps: p.Deps}
		pkg.TestMain = p.Name == "main" && p.ForTest == "" && strings.HasSuffix(p.ImportPath, ".test")
		pkg.Tests = len(p.TestGoFiles)+len(p.XTestGoFiles) > 0
		pkg.CgoTools = cgoTools(p)
		pkg.Files = slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles,
			p.SwigCXXFiles, p.SysoFiles, p.IgnoredGoFiles, p.IgnoredOtherFiles, p.TestGoFiles, p.XTestGoFiles, p.EmbedFiles,
			p.TestEmbedFiles, p.XTestEmbedFiles)
		c.byPath[p.ImportPath] = len(c.packages)
		c.packages = append(c.packages, pkg)
	}
	return c, nil
}

func cgoTools(p closurePackage) []string {
	var out []string
	if len(p.CgoFiles)+len(p.SwigFiles)+len(p.SwigCXXFiles) > 0 {
		out = append(out, "CC")
	}
	if len(p.CXXFiles)+len(p.SwigCXXFiles) > 0 && len(out) > 0 {
		out = append(out, "CXX")
	}
	if len(p.FFiles) > 0 && len(out) > 0 {
		out = append(out, "FC")
	}
	if len(p.SwigFiles)+len(p.SwigCXXFiles) > 0 {
		out = append(out, "swig")
	}
	if len(p.CgoPkgConfig) > 0 {
		out = append(out, "pkg-config")
	}
	return out
}

// For returns the packages that running units needs, sorted by import path: every listed package whose root is a unit,
// its test variants and their dependencies; with no units, every listed package.
func (c Closure) For(units []string) []Package {
	keep := map[string]bool{}
	var add func(path string)
	add = func(path string) {
		if keep[path] {
			return
		}
		keep[path] = true
		if i, ok := c.byPath[path]; ok {
			for _, d := range c.packages[i].Deps {
				add(d)
			}
		}
	}
	for _, p := range c.packages {
		if len(units) == 0 || slices.Contains(units, p.Root) {
			add(p.ImportPath)
		}
	}
	var out []Package
	for _, p := range c.packages {
		if keep[p.ImportPath] {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b Package) int { return strings.Compare(a.ImportPath, b.ImportPath) })
	return out
}

func decodeAll[T any](data []byte) ([]T, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var out []T
	for {
		var v T
		err := dec.Decode(&v)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
}
