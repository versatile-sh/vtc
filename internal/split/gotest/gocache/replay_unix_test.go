//go:build linux || darwin

package gocache_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest/gocache"
)

type goModule struct {
	dir, cache, outside, graph string
	env                        map[string]string
}

func newGoModule(t *testing.T) *goModule {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	m := &goModule{dir: t.TempDir(), cache: t.TempDir(), outside: filepath.Join(t.TempDir(), "outside.txt"), graph: filepath.Join(t.TempDir(), "graph.json")}
	test := "package p\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestReads(t *testing.T) {\n\t_ = os.Getenv(\"REPLAY_VAR\")\n" +
		"\tif _, err := os.ReadFile(\"testdata/in.txt\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n\t_, _ = os.ReadFile(" + strings.ReplaceAll(`"`+m.outside+`"`, `\`, `\\`) + ")\n}\n"
	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n", "p/p.go": "package p\n", "p/p_test.go": test, "p/testdata/in.txt": "one\n",
	}
	for name, content := range files {
		path := filepath.Join(m.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(m.outside, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.age(t, "p/testdata/in.txt", time.Hour)
	m.env = map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m.env[k] = v
		}
	}
	for k, v := range map[string]string{
		"GOCACHE": m.cache, "GOFLAGS": "", "GOTOOLCHAIN": "local", "GOWORK": "off", "GODEBUG": "", "REPLAY_VAR": "a", "PWD": m.dir,
	} {
		m.env[k] = v
	}
	return m
}

func (m *goModule) age(t *testing.T, name string, by time.Duration) {
	t.Helper()
	old := time.Now().Add(-by)
	if err := os.Chtimes(filepath.Join(m.dir, name), old, old); err != nil {
		t.Fatal(err)
	}
}

func (m *goModule) goCmd(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = m.dir
	for k, v := range m.env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (m *goModule) goTestCached(t *testing.T) bool {
	t.Helper()
	out := m.goCmd(t, "test", "-"+gocache.GraphFlag+"="+m.graph, "-json", "./p")
	return strings.Contains(out, `(cached)`)
}

func (m *goModule) replays(t *testing.T) error {
	t.Helper()
	data, err := os.ReadFile(m.graph)
	if err != nil {
		t.Fatal(err)
	}
	links, err := gocache.Links(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	call, err := gocache.ParseCall([]string{"-json", "./p"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := gocache.Open(m.cache, strings.TrimSpace(m.goCmd(t, "env", "GOVERSION")))
	if err != nil {
		t.Fatal(err)
	}
	env := gocache.Env{Lookup: func(name string) (string, bool) { v, ok := m.env[name]; return v, ok }}
	return c.Replays(gocache.Package{Dir: filepath.Join(m.dir, "p"), Root: m.dir, LinkID: links["example.com/m/p"]}, call.TestArgs, env, time.Now())
}

func TestReplaysAgreesWithGoTestOnEveryChange(t *testing.T) {
	m := newGoModule(t)
	if m.goTestCached(t) {
		t.Fatal("the first go test of a fresh cache replayed")
	}
	steps := []struct {
		name    string
		replays bool
		change  func(t *testing.T)
	}{
		{"nothing changed", true, func(*testing.T) {}},
		{"a variable the test reads changed", false, func(*testing.T) { m.env["REPLAY_VAR"] = "b" }},
		{"nothing changed again", true, func(*testing.T) {}},
		{"a file the test reads was touched, its content the same", false, func(t *testing.T) {
			t.Helper()
			m.age(t, "p/testdata/in.txt", 30*time.Minute)
		}},
		{"a file outside the module the test reads changed", true, func(t *testing.T) {
			t.Helper()
			if err := os.WriteFile(m.outside, []byte("changed\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"go clean -testcache ran", false, func(t *testing.T) {
			t.Helper()
			m.goCmd(t, "clean", "-testcache")
		}},
		{"GODEBUG changed", false, func(*testing.T) { m.env["GODEBUG"] = "panicnil=1" }},
		{"a variable the test reads was unset", false, func(*testing.T) { delete(m.env, "REPLAY_VAR") }},
	}
	for _, s := range steps {
		s.change(t)
		mirrored := m.replays(t)
		if cached := m.goTestCached(t); cached != s.replays || (mirrored == nil) != s.replays {
			t.Fatalf("%s: want a replay %v; go test replayed %v and Replays says %v", s.name, s.replays, cached, mirrored)
		}
	}
}

func nextFileTime(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	var first time.Time
	for range 1 << 20 {
		if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		if first.IsZero() {
			first = info.ModTime()
		}
		if info.ModTime().After(first) {
			return
		}
	}
	t.Fatal("the file system gives every file the same time")
}

func TestStampChangesWithEveryWriteAndNotWithAMereRead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, changed, ok := gocache.Stamp(file)
	if !ok || changed.IsZero() {
		t.Fatalf("Stamp = %q %v %v", first, changed, ok)
	}
	if _, err := os.ReadFile(file); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := gocache.Stamp(file); again != first {
		t.Fatalf("a read changed the stamp: %q, then %q", first, again)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	nextFileTime(t)
	if err := os.WriteFile(file, []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if after, _, _ := gocache.Stamp(file); after == first {
		t.Fatal("a write of the same size with the modification time set back left the stamp as it was")
	}
	missing, _, ok := gocache.Stamp(filepath.Join(t.TempDir(), "absent"))
	if !ok || !strings.Contains(missing, "absent") {
		t.Fatalf("a missing file stamps %q %v", missing, ok)
	}
}

func TestStampSeesThroughASymlinkAndAPlainFileAllocatesAtMostThreeTimes(t *testing.T) {
	dir := t.TempDir()
	target, link, dangling := filepath.Join(dir, "t"), filepath.Join(dir, "l"), filepath.Join(dir, "d")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone"), dangling); err != nil {
		t.Fatal(err)
	}
	viaLink, _, ok := gocache.Stamp(link)
	if !ok || strings.Count(viaLink, ";") != 2 || strings.Contains(viaLink, "absent") {
		t.Fatalf("a symlink stamps %q %v, want the target then the link", viaLink, ok)
	}
	plain, _, _ := gocache.Stamp(target)
	if strings.Count(plain, ";") != 2 || viaLink == plain {
		t.Fatalf("plain %q, symlink %q", plain, viaLink)
	}
	if got, _, ok := gocache.Stamp(dangling); !ok || !strings.HasPrefix(got, "absent;") || strings.Count(got, ";") != 2 {
		t.Fatalf("a dangling symlink stamps %q %v, want an absent target then the link", got, ok)
	}
	if n := testing.AllocsPerRun(20, func() { gocache.Stamp(target) }); n > 3 {
		t.Fatalf("Stamp of a plain file allocates %.0f times, want at most 3", n)
	}
}
