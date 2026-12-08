package impact

import (
	"bytes"
	"strings"
	"testing"
)

func TestBlocksMapOntoFuncDecls(t *testing.T) {
	src := []byte("package a\n\nfunc A() int {\n\treturn 1\n}\n\nfunc B() int {\n\treturn 2\n}\n\ntype T struct{}\n\nfunc (t *T) M() int {\n\treturn 3\n}\n\nfunc init() { _ = 1 }\n\nfunc Empty() {}\n")
	info, err := analyze("a.go", "a/a.go", "a/a.go", src)
	if err != nil {
		t.Fatal(err)
	}
	aLine, aCol := lineCol(src, "return 1")
	bLine, bCol := lineCol(src, "return 2")
	mLine, mCol := lineCol(src, "return 3")
	if got, ok := info.enclose(aLine, aCol); !ok || got != "a/a.go#A" {
		t.Fatalf("A: %s %v", got, ok)
	}
	if got, ok := info.enclose(bLine, bCol); !ok || got != "a/a.go#B" {
		t.Fatalf("B: %s %v", got, ok)
	}
	if got, ok := info.enclose(mLine, mCol); !ok || got != "a/a.go#*T.M" {
		t.Fatalf("M: %s %v", got, ok)
	}
	blocks := []block{
		{file: "example.com/m/a/a.go", startLine: aLine, startCol: aCol, endLine: aLine, endCol: aCol + 1, numStmt: 1, count: 1},
		{file: "example.com/m/a/a.go", startLine: bLine, startCol: bCol, endLine: bLine, endCol: bCol + 1, numStmt: 1, count: 0},
		{file: "example.com/m/a/a.go", startLine: mLine, startCol: mCol, endLine: mLine, endCol: mCol + 1, numStmt: 1, count: 1},
	}
	funcs, seen, err := blocksToFuncs(blocks, []fileInfo{info})
	if err != nil {
		t.Fatal(err)
	}
	if !funcs["a/a.go#A"] || !funcs["a/a.go#*T.M"] || funcs["a/a.go#B"] {
		t.Fatalf("covered %v", funcs)
	}
	if !seen["a/a.go"] {
		t.Fatal("file was not seen")
	}
	var empty bool
	for _, fn := range info.funcs {
		if fn.name == "Empty" {
			empty = fn.empty
		}
		if fn.name == "init" && fn.id != "a/a.go#init" {
			t.Fatalf("init id %s", fn.id)
		}
	}
	if !empty {
		t.Fatal("empty body was mapped as a statement")
	}
}

func TestSkeletonIgnoresBodiesAndKeepsTheRest(t *testing.T) {
	base := []byte("package a\n\n// keep\nimport \"fmt\"\n\nfunc A() int { return fmt.Sprint(1) }\n")
	body := []byte("package a\n\n// keep\nimport \"fmt\"\n\nfunc A() int { return fmt.Sprint(2) }\n")
	comment := []byte("package a\n\n// changed\nimport \"fmt\"\n\nfunc A() int { return fmt.Sprint(1) }\n")
	baseInfo, err := analyze("a.go", "a/a.go", "a/a.go", base)
	if err != nil {
		t.Fatal(err)
	}
	bodyInfo, err := analyze("a.go", "a/a.go", "a/a.go", body)
	if err != nil {
		t.Fatal(err)
	}
	commentInfo, err := analyze("a.go", "a/a.go", "a/a.go", comment)
	if err != nil {
		t.Fatal(err)
	}
	if baseInfo.skel != bodyInfo.skel {
		t.Fatal("a body edit changed the skeleton")
	}
	if baseInfo.skel == commentInfo.skel {
		t.Fatal("a comment edit kept the skeleton")
	}
	if baseInfo.funcs[0].hash == bodyInfo.funcs[0].hash {
		t.Fatal("a body edit kept the body hash")
	}
}

func TestOpaqueSources(t *testing.T) {
	cases := []string{
		"package a\nimport \"os/exec\"\nfunc A() { exec.LookPath(\"x\") }\n",
		"package a\nimport \"debug/elf\"\nfunc A() { _ = elf.File{} }\n",
		"package a\nimport \"go/ast\"\nfunc A() { _ = ast.Ident{} }\n",
		"package a\nimport \"C\"\nfunc A() {}\n",
		"package a\n//go:embed f.txt\nvar b []byte\n",
		"package a\n//go:linkname A runtime.foo\nfunc A() {}\n",
	}
	for _, src := range cases {
		info, err := analyze("a.go", "a/a.go", "a/a.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if info.opaque == "" {
			t.Fatalf("not opaque:\n%s", src)
		}
	}
	info, err := analyze("a.go", "a/a.go", "a/a.go", []byte("package a\nimport \"os\"\nfunc A() { os.Exit(0) }\n"))
	if err != nil || info.opaque != "" {
		t.Fatalf("os import: %q %v", info.opaque, err)
	}
}

func TestTestsOnlyFile(t *testing.T) {
	okSrc := "package a\nimport \"testing\"\nfunc TestA(t *testing.T) {}\nfunc ExampleA() {}\n"
	tests, ok, err := testsOnly([]byte(okSrc))
	if err != nil || !ok || strings.Join(tests, ",") != "TestA,ExampleA" {
		t.Fatalf("%v %v %v", tests, ok, err)
	}
	if _, ok, err := testsOnly([]byte("package a\nimport \"testing\"\nfunc help() {}\nfunc TestA(t *testing.T) {}\n")); err != nil || ok {
		t.Fatal("helper was accepted")
	}
}

func lineCol(src []byte, needle string) (int, int) {
	i := bytes.Index(src, []byte(needle))
	line, col := 1, 1
	for _, c := range src[:i] {
		if c == '\n' {
			line++
			col = 1
			continue
		}
		col++
	}
	return line, col
}
