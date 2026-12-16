package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local", "VXTEST_PATCH_LINK=off"}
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
	time.Sleep(1100 * time.Millisecond)
	runs(0, "xxx")
	runs(0, "xxx")
}

func TestATestThatListsTheProjectFolderIsReplayedFromTheSecondRunOn(t *testing.T) {
	bin, ran := builtVtc(t), filepath.Join(t.TempDir(), "ran")
	dir, home := engineProject(t, ran), t.TempDir()
	body := "package m\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestList(t *testing.T) {\n\tf, err := os.OpenFile(\"" + ran + "\", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\t_, _ = f.WriteString(\"x\")\n\tf.Close()\n\tif _, err := os.ReadDir(\".\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "m_test.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local", "VXTEST_PATCH_LINK=off"}
	for _, c := range []struct{ file, times string }{{"", "x"}, {"", "x"}, {"", "x"}, {"new.txt", "xx"}} {
		if c.file != "" {
			if err := os.WriteFile(filepath.Join(dir, c.file), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bin, "run", "--all")
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("vtc run: %v\n%s", err, out)
		}
		if got, err := os.ReadFile(ran); err != nil || string(got) != c.times {
			t.Fatalf("after a new file %q the test ran %d times, want %d (%v)", c.file, len(got), len(c.times), err)
		}
	}
}

func TestAnUnsplitGoTestStepRunsThroughTheEngineButNotTheReferenceRun(t *testing.T) {
	bin, ran := builtVtc(t), filepath.Join(t.TempDir(), "ran")
	dir, home := engineProject(t, ran), t.TempDir()
	const plain = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n"
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local", "VXTEST_PATCH_LINK=off"}
	kept := filepath.Join(home, "vtc", "vxtest")
	for _, c := range []struct {
		yml, mode, extra string
		engine           bool
	}{
		{plain, "--serial", "A=b", false},
		{plain, "--all", "VTC_ENGINE=go", false},
		{plain, "--all", "VTC_VXTEST=off", false},
		{plain + "        env: {VTC_ENGINE: go}\n", "--all", "A=b", false},
		{plain + "        split: {by: gotest, engine: go, shards: 2, modules: [.]}\n", "--all", "A=b", false},
		{plain, "--all", "A=b", true},
	} {
		if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(c.yml), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "run", c.mode)
		cmd.Dir, cmd.Env = dir, append(env[:len(env):len(env)], c.extra)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("vtc run %s, %s: %v\n%s", c.mode, c.extra, err, out)
		}
		if _, err := os.Stat(kept); (err == nil) != c.engine {
			t.Fatalf("vtc run %s, %s, %q: engine cache %v, want the engine to run: %v", c.mode, c.extra, c.yml, err, c.engine)
		}
	}
	log, err := filepath.Glob(filepath.Join(dir, ".vtc", "runs", "*parallel", "steps", "test*.log"))
	if err != nil || len(log) == 0 {
		t.Fatalf("no log: %v", err)
	}
	for _, path := range log {
		data, err := os.ReadFile(path)
		if err != nil || !strings.HasPrefix(string(data), "$ go test ./...\nok  \texample.com/m/a\t") {
			t.Fatalf("%s holds %q (%v), want what go test prints", path, data, err)
		}
	}
}

func TestACheckoutIsNeverAnsweredWithTheTestBinaryOfAnother(t *testing.T) {
	bin, home := builtVtc(t), t.TempDir()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local", "VXTEST_PATCH_LINK=off"}
	for _, c := range []struct {
		data string
		code int
	}{{"good", 0}, {"bad", 1}} {
		dir := engineProject(t, filepath.Join(t.TempDir(), "ran"))
		for name, body := range map[string]string{
			"a/data.txt":  c.data,
			"a/a_test.go": "package a\n\nimport (\n\t\"os\"\n\t\"path/filepath\"\n\t\"runtime\"\n\t\"testing\"\n)\n\nfunc TestOwnData(t *testing.T) {\n\t_, file, _, _ := runtime.Caller(0)\n\tb, err := os.ReadFile(filepath.Join(filepath.Dir(file), \"data.txt\"))\n\tif err != nil || string(b) != \"good\" {\n\t\tt.Fatal(file, string(b), err)\n\t}\n}\n",
			"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bin, "run", "--all")
		cmd.Dir, cmd.Env = dir, env
		if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != c.code {
			t.Fatalf("checkout with %s data: exit %d, want %d\n%s", c.data, cmd.ProcessState.ExitCode(), c.code, out)
		}
	}
}

func TestAPassWithoutATraceAfterAnEditOutlivesTheRecordsOfTheRun(t *testing.T) {
	bin, ran := builtVtc(t), filepath.Join(t.TempDir(), "ran")
	dir, home := engineProject(t, ran), t.TempDir()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goTool) + ":/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + home, "GOCACHE=" + filepath.Join(home, "go"), "GOWORK=off", "GOTOOLCHAIN=local", "VXTEST_PATCH_LINK=off", "VXTEST_SPAWNTRACE=late"}
	source := filepath.Join(dir, "a", "a_test.go")
	before, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ add, times string }{{"", "x"}, {"\nvar _ = 1\n", "xx"}, {"", "xx"}, {"", "xx"}} {
		if c.add != "" {
			if err := os.WriteFile(source, append(before, c.add...), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(bin, "run", "--all")
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("vtc run: %v\n%s", err, out)
		}
		if got, err := os.ReadFile(ran); err != nil || string(got) != c.times {
			t.Fatalf("run %d: the test ran %d times in all, want %d (%v)", i+1, len(got), len(c.times), err)
		}
	}
}
