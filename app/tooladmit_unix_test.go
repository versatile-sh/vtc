//go:build unix

package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/tooladmit"
)

func TestBuildsThroughToolAdmissionShareGosCacheWithPlainBuilds(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.22\n",
		"a/a.go":       "package a\n\nfunc A() int { return 1 }\n",
		"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(A())\n\t}\n}\n",
		"main/main.go": "package main\n\nimport \"example.com/m/a\"\n\nfunc main() { _ = a.A() }\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := tooladmit.Listen(2)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	env := append(os.Environ(), "GOCACHE="+t.TempDir(), "GOFLAGS=", suiteEnv+"=1")
	gotest := func(extra []string, args ...string) string {
		cmd := exec.CommandContext(t.Context(), "go", append([]string{"test", "-count=1"}, args...)...)
		cmd.Dir, cmd.Env = dir, append(env, extra...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go test %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	gotest([]string{tooladmit.SocketEnv + "=" + srv.Socket()}, "-toolexec="+os.Args[0], "./...")
	if st := srv.Close(); st.Actions == 0 {
		t.Fatalf("no tool asked for admission: %+v", st)
	}
	if out := gotest(nil, "-x", "./..."); strings.Contains(out, "/compile ") {
		t.Fatalf("a plain go test compiled again what the admitted one built, so -toolexec changed go's cache keys:\n%s", out)
	}
}
