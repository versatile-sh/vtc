package impact

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type fnMeta struct {
	id    string
	name  string
	hash  string
	empty bool
	test  bool
	recv  bool
}

type posSpan struct {
	id         string
	start, end token.Pos
}

type fileInfo struct {
	relRoot string
	relMod  string
	abs     string
	skel    string
	funcs   []fnMeta
	spans   []posSpan
	opaque  string
	fset    *token.FileSet
	test    bool
	spawns  bool
}

func analyze(abs, relRoot, relMod string, src []byte) (fileInfo, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, abs, src, parser.SkipObjectResolution)
	if err != nil {
		return fileInfo{}, err
	}
	info := fileInfo{
		relRoot: relRoot,
		relMod:  relMod,
		abs:     abs,
		skel:    skeleton(src, fset, f),
		opaque:  fileOpaque(src, f),
		fset:    fset,
		test:    strings.HasSuffix(relRoot, "_test.go"),
		spawns:  startsProcess(f),
	}
	seen := map[string]int{}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}
		id := funcID(relRoot, fn)
		h := hashOf(nil)
		empty := true
		if fn.Body != nil {
			s := fset.Position(fn.Body.Pos()).Offset
			e := fset.Position(fn.Body.End()).Offset
			if s < 0 || e > len(src) || s > e {
				return fileInfo{}, fmt.Errorf("function %s position", fn.Name.Name)
			}
			h = hashOf(src[s:e])
			empty = len(fn.Body.List) == 0
			if !empty {
				info.spans = append(info.spans, posSpan{id: id, start: fn.Body.Pos(), end: fn.Body.End()})
			}
		}
		if i, ok := seen[id]; ok {
			prev := info.funcs[i]
			prev.hash = hashOf([]byte(prev.hash + "\n" + h))
			if !empty {
				prev.empty = false
			}
			info.funcs[i] = prev
			continue
		}
		meta := fnMeta{id: id, name: fn.Name.Name, hash: h, empty: empty, recv: fn.Recv != nil}
		if info.test {
			meta.test = isListedTest(fn)
		}
		seen[id] = len(info.funcs)
		info.funcs = append(info.funcs, meta)
	}
	return info, nil
}

func skeleton(src []byte, fset *token.FileSet, f *ast.File) string {
	type cut struct{ start, end int }
	var cuts []cut
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		cuts = append(cuts, cut{fset.Position(fn.Body.Pos()).Offset, fset.Position(fn.Body.End()).Offset})
	}
	var b bytes.Buffer
	prev := 0
	for _, c := range cuts {
		if c.start < prev || c.end > len(src) || c.start > c.end {
			continue
		}
		b.Write(src[prev:c.start])
		prev = c.end
	}
	b.Write(src[prev:])
	return hashOf(b.Bytes())
}

func funcID(rel string, fn *ast.FuncDecl) string {
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		return rel + "#" + typeString(fn.Recv.List[0].Type) + "." + fn.Name.Name
	}
	return rel + "#" + fn.Name.Name
}

func typeString(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + typeString(t.X)
	case *ast.SelectorExpr:
		return typeString(t.X) + "." + t.Sel.Name
	case *ast.IndexExpr:
		return typeString(t.X) + "[" + typeString(t.Index) + "]"
	case *ast.IndexListExpr:
		parts := make([]string, len(t.Indices))
		for i, ix := range t.Indices {
			parts[i] = typeString(ix)
		}
		return typeString(t.X) + "[" + strings.Join(parts, ", ") + "]"
	default:
		return ""
	}
}

func fileOpaque(src []byte, f *ast.File) string {
	if bytes.Contains(src, []byte("//go:linkname")) {
		return "contains //go:linkname"
	}
	if bytes.Contains(src, []byte("//go:embed")) {
		return "contains //go:embed"
	}
	if f == nil {
		return ""
	}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		switch {
		case p == "C":
			return "uses cgo"
		case forbiddenImport(p):
			return "imports " + p
		}
	}
	if startsProcess(f) {
		return "starts a process"
	}
	return ""
}

var processStarters = map[string][]string{
	"os":                       {"StartProcess"},
	"syscall":                  {"Exec", "ForkExec", "StartProcess", "CreateProcess", "CreateProcessAsUser"},
	"golang.org/x/sys/unix":    {"Exec", "ForkExec"},
	"golang.org/x/sys/windows": {"CreateProcess", "CreateProcessAsUser"},
}

func fileStartsProcess(abs string) bool {
	src, err := os.ReadFile(filepath.Clean(abs))
	if err != nil {
		return true
	}
	fset := token.NewFileSet()
	head, err := parser.ParseFile(fset, abs, src, parser.ImportsOnly)
	if err != nil {
		return true
	}
	if !slices.ContainsFunc(head.Imports, func(imp *ast.ImportSpec) bool {
		_, ok := processStarters[strings.Trim(imp.Path.Value, `"`)]
		return ok
	}) {
		return false
	}
	f, err := parser.ParseFile(fset, abs, src, parser.SkipObjectResolution)
	return err != nil || startsProcess(f)
}

func startsProcess(f *ast.File) bool {
	if f == nil {
		return false
	}
	names := map[string][]string{}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		funcs, ok := processStarters[p]
		if !ok {
			continue
		}
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name == "." {
			return true
		}
		names[name] = funcs
	}
	if len(names) == 0 {
		return false
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || found {
			return !found
		}
		if x, ok := sel.X.(*ast.Ident); ok && slices.Contains(names[x.Name], sel.Sel.Name) {
			found = true
		}
		return !found
	})
	return found
}

func forbiddenImport(p string) bool {
	switch p {
	case "os/exec", "syscall", "plugin", "go/parser", "go/build", "go/packages", "go/types", "go/ast":
		return true
	}
	return p == "debug" || strings.HasPrefix(p, "debug/")
}

func isListedTest(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Name == nil || fn.Recv != nil || fn.Name.Name == "TestMain" {
		return false
	}
	return testPrefix(fn.Name.Name, "Test") || testPrefix(fn.Name.Name, "Fuzz") || testPrefix(fn.Name.Name, "Example")
}

func testPrefix(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

func testsOnly(src []byte) (tests []string, ok bool, err error) {
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, false, err
	}
	for _, d := range f.Decls {
		switch n := d.(type) {
		case *ast.GenDecl:
			if n.Tok != token.IMPORT {
				return nil, false, nil
			}
		case *ast.FuncDecl:
			if !isListedTest(n) {
				return nil, false, nil
			}
			tests = append(tests, n.Name.Name)
		default:
			return nil, false, nil
		}
	}
	return tests, true, nil
}

func (f fileInfo) match(profile string) bool {
	p := path.Clean(profile)
	if p == f.relRoot || p == f.relMod || p == path.Clean(f.abs) {
		return true
	}
	if f.relMod != "" && strings.HasSuffix(p, "/"+f.relMod) {
		return true
	}
	if f.relRoot != "" && f.relRoot != f.relMod && strings.HasSuffix(p, "/"+f.relRoot) {
		return true
	}
	return false
}

func (f fileInfo) enclose(line, col int) (string, bool) {
	var tf *token.File
	for _, sp := range f.spans {
		if sp.start.IsValid() {
			tf = f.fset.File(sp.start)
			break
		}
	}
	if tf == nil || line < 1 || line > tf.LineCount() || col < 1 {
		return "", false
	}
	pos := tf.LineStart(line) + token.Pos(col-1)
	base := token.Pos(tf.Base())
	if pos < base || pos >= base+token.Pos(tf.Size()) {
		return "", false
	}
	best := ""
	bestLen := int(^uint(0) >> 1)
	for _, sp := range f.spans {
		if pos >= sp.start && pos < sp.end {
			n := int(sp.end - sp.start)
			if n < bestLen {
				best, bestLen = sp.id, n
			}
		}
	}
	return best, best != ""
}

func isInitID(id string) bool {
	name := id[strings.LastIndex(id, "#")+1:]
	return name == "init"
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
