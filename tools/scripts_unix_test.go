//go:build unix

package tools_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCombineKeepsTheFirstNonZeroExit(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"a shard killed by a signal": {"1.0 0.5 100 0\n2.0 1.0 200 0\n3.0 1.5 300 -9\n", "4.00 3.00 300.00 -9"},
		"a shard that exits 1":       {"1.0 0.5 100 0\n2.0 1.0 200 1\n3.0 1.5 300 0\n", "4.00 3.00 300.00 1"},
		"prepare failed first":       {"1.0 0.5 100 2\n2.0 1.0 200 0\n3.0 1.5 300 -9\n", "4.00 3.00 300.00 2"},
		"every part passed":          {"1.0 0.5 100 0\n2.0 1.0 200 0\n", "3.00 1.50 200.00 0"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := script(t, nil, c.in, "awk", "-f", "bench/combine.awk")
			if err != nil {
				t.Fatalf("combine: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(out); got != c.want {
				t.Fatalf("combine = %q, want %q", got, c.want)
			}
		})
	}
}

func TestVxlintRemovesItsCloneAfterTheBuild(t *testing.T) {
	cases := map[string]struct {
		build   string
		wantBin bool
	}{
		"build passes": {"o=; while [ $# -gt 0 ]; do [ \"$1\" = -o ] && o=$2; shift; done; printf '#!/bin/sh\\necho linted\\n' > \"$o\"; chmod +x \"$o\"", true},
		"build fails":  {"exit 3", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bin, cache := t.TempDir(), t.TempDir()
			fake(t, bin, "git", "exit 0")
			fake(t, bin, "go", c.build)
			env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "XDG_CACHE_HOME=" + cache, "VXLINT_REV=rev"}
			out, err := script(t, env, "", "bash", "vxlint.sh")
			if c.wantBin && (err != nil || strings.TrimSpace(out) != "linted") {
				t.Fatalf("vxlint.sh = %q, %v; want the built binary to run", out, err)
			}
			if !c.wantBin && err == nil {
				t.Fatalf("vxlint.sh passed on a failed build: %q", out)
			}
			entries, err := os.ReadDir(filepath.Join(cache, "vtc", "vxlint", "rev"))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			want := ""
			if c.wantBin {
				want = "vxlint"
			}
			if got := strings.Join(names, " "); got != want {
				t.Fatalf("cache holds %q, want %q", got, want)
			}
		})
	}
}

func fake(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func script(t *testing.T, env []string, stdin string, name string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	})
	out, err := cmd.CombinedOutput()
	return string(out), err
}
