package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func builtVtc(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vtc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build vtc: %v\n%s", err, out)
	}
	return bin
}

func engineProject(t *testing.T, ran string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":     "module example.com/m\n\ngo 1.24\n",
		"a/data.txt": "one\n",
		"a/a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"os/exec\"\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestChild(t *testing.T) {\n" +
			"\tf, err := os.OpenFile(\"" + ran + "\", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\t_, _ = f.WriteString(\"x\")\n\tf.Close()\n" +
			"\tout, err := exec.Command(\"cat\", \"data.txt\").Output()\n\tif err != nil || strings.Contains(string(out), \"bad\") {\n\t\tt.Fatal(string(out), err)\n\t}\n}\n",
		"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split:\n          by: gotest\n          shards: 2\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "base"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args, err, out)
		}
	}
	return dir
}

func TestARunInProcessReplaysATestWhoseChildReadsTheProjectUntilThatFileChanges(t *testing.T) {
	bin, ran := builtVtc(t), filepath.Join(t.TempDir(), "ran")
	dir, home := engineProject(t, ran), t.TempDir()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local"}
	runs := func(want int, times string) {
		t.Helper()
		cmd := exec.Command(bin, "run", "--all")
		cmd.Dir, cmd.Env = dir, env
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != want {
			t.Fatalf("vtc run exited %d, want %d\n%s", code, want, out)
		}
		if got, err := os.ReadFile(ran); err != nil || string(got) != times {
			t.Fatalf("the test ran %d times, want %d (%v)\n%s", len(got), len(times), err, out)
		}
	}
	runs(0, "x")
	runs(0, "x")
	runs(0, "x")
	if err := os.WriteFile(filepath.Join(dir, "a", "data.txt"), []byte("bad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runs(1, "xx")
	if err := os.WriteFile(filepath.Join(dir, "a", "data.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runs(0, "xxx")
	runs(0, "xxx")
}
