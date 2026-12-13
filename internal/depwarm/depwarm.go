// Package depwarm compiles the dependencies of a module's tests into the go build cache, and counts what a build compiled.
package depwarm

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/golist"
)

var boolFlags = map[string]bool{"race": true, "msan": true, "asan": true, "cover": true, "trimpath": true, "linkshared": true}

var valueFlags = map[string]bool{
	"covermode": true, "coverpkg": true, "tags": true, "gcflags": true, "asmflags": true, "ldflags": true, "mod": true,
	"modfile": true, "pgo": true, "buildvcs": true, "vet": true, "installsuffix": true, "compiler": true, "gccgoflags": true,
	"buildmode": true, "toolexec": true, "overlay": true,
}

// BuildFlags keeps the words of go test flags that change what go compiles, as -name or -name=value, dropping the rest.
// A flag given as two words is joined; an unknown flag drops the next word when it is not a flag.
func BuildFlags(words []string) []string {
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") {
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(w, "-"), "=")
		next := i+1 < len(words) && !strings.HasPrefix(words[i+1], "-")
		switch {
		case boolFlags[name]:
			out = append(out, "-"+name+suffix(value, hasValue))
		case valueFlags[name] && hasValue:
			out = append(out, "-"+name+"="+value)
		case valueFlags[name] && next:
			out = append(out, "-"+name+"="+words[i+1])
			i++
		case !hasValue && next:
			i++
		}
	}
	return out
}

func suffix(value string, hasValue bool) string {
	if !hasValue {
		return ""
	}
	return "=" + value
}

// ListFlags returns the build flags go list accepts: every one but -vet, which only go test reads.
func ListFlags(build []string) []string {
	return slices.DeleteFunc(slices.Clone(build), func(f string) bool { return strings.HasPrefix(f, "-vet=") || f == "-vet" })
}

// Imports returns, sorted and once each, the packages outside the local modules that local packages and their tests import.
// Local means the main module, a workspace module or a module replaced by a directory, as golist.Module.Local says.
func Imports(pkgs []golist.Package) []string {
	seen, local := map[string]bool{}, localPaths(pkgs)
	var out []string
	for _, p := range pkgs {
		if p.Standard || !p.Module.Local() || strings.HasSuffix(golist.Bare(p.ImportPath), ".test") {
			continue
		}
		for _, imp := range p.Imports {
			bare := golist.Bare(imp)
			if seen[bare] || local[bare] || !importable(bare) {
				continue
			}
			seen[bare] = true
			out = append(out, bare)
		}
	}
	slices.Sort(out)
	return out
}

func localPaths(pkgs []golist.Package) map[string]bool {
	out := map[string]bool{}
	for _, p := range pkgs {
		if !p.Standard && p.Module.Local() {
			out[golist.Bare(p.ImportPath)] = true
		}
	}
	return out
}

func importable(path string) bool {
	if path == "C" || path == "unsafe" || strings.HasPrefix(path, "vendor/") {
		return false
	}
	return !slices.Contains(strings.Split(path, "/"), "internal")
}

// Source returns the Go file of package name that imports every path for its side effects only.
func Source(name string, paths []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n", name)
	if len(paths) == 0 {
		return b.String()
	}
	b.WriteString("\nimport (\n")
	for _, p := range paths {
		fmt.Fprintf(&b, "\t_ %q\n", p)
	}
	b.WriteString(")\n")
	return b.String()
}

// Counts is what one go command did to the dependency packages: compile actions in the graph, the ones that ran
// the compiler (Compiled, by import path), and the vet runs of dependencies.
type Counts struct {
	Built    int
	Compiled []string
	Vetted   []string
}

type action struct {
	Mode    string
	Package string
	Cmd     []string
}

// Count reads the action graph go writes with -debug-actiongraph and counts the actions of the packages isDep accepts.
func Count(graph []byte, isDep func(importPath string) bool) (Counts, error) {
	var actions []action
	if err := json.Unmarshal(graph, &actions); err != nil {
		return Counts{}, fmt.Errorf("decode the go action graph: %w", err)
	}
	var c Counts
	for _, a := range actions {
		if a.Package == "" || !isDep(a.Package) {
			continue
		}
		switch a.Mode {
		case "build":
			c.Built++
			if len(a.Cmd) > 0 {
				c.Compiled = append(c.Compiled, a.Package)
			}
		case "vet":
			if len(a.Cmd) > 0 {
				c.Vetted = append(c.Vetted, a.Package)
			}
		}
	}
	slices.Sort(c.Compiled)
	slices.Sort(c.Vetted)
	return c, nil
}

// Dependency reports whether an action's package is a dependency and not one under test, a test variant or a test main.
func Dependency(importPath string, local func(string) bool) bool {
	return !strings.Contains(importPath, " ") && !strings.HasSuffix(importPath, ".test") && !local(importPath)
}
