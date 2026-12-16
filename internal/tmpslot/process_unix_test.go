//go:build unix

package tmpslot_test

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/tmpslot"
)

const holderEnv = "TMPSLOT_TEST_HOLD"

var held *tmpslot.Slot

func TestMain(m *testing.M) {
	if base := os.Getenv(holderEnv); base != "" {
		s, err := tmpslot.Acquire(base)
		if err != nil {
			os.Exit(3)
		}
		held = s
		_, _ = os.Stdout.WriteString(s.Path + "\n")
		select {}
	}
	os.Exit(m.Run())
}

func holder(t *testing.T, base string) (*exec.Cmd, string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), holderEnv+"="+base)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("holder: %v", err)
	}
	return cmd, strings.TrimSpace(line)
}

func TestAnotherProcessTakesTheNextSlot(t *testing.T) {
	base := t.TempDir()
	_, theirs := holder(t, base)
	ours := acquire(t, base)
	defer release(t, ours)
	if theirs != filepath.Join(base, "0") || ours.Path != filepath.Join(base, "1") {
		t.Fatalf("holder %q, us %q: a concurrent run must take slot 1", theirs, ours.Path)
	}
}

func TestALockLeftByADeadProcessIsReclaimed(t *testing.T) {
	base := t.TempDir()
	cmd, theirs := holder(t, base)
	if err := os.WriteFile(filepath.Join(theirs, "junk"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err := os.Stat(theirs + ".lock"); err != nil {
		t.Fatalf("the dead holder's lock file must still be there: %v", err)
	}
	ours := acquire(t, base)
	defer release(t, ours)
	if ours.Path != theirs {
		t.Fatalf("got %q, want the dead holder's slot %q", ours.Path, theirs)
	}
	if entries, _ := os.ReadDir(ours.Path); len(entries) != 0 {
		t.Fatalf("reclaimed slot holds %v, want it empty", entries)
	}
}

func TestRootIsPrivateToTheUser(t *testing.T) {
	temp := t.TempDir()
	root, err := tmpslot.Root(temp)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 || filepath.Dir(root) != temp {
		t.Fatalf("root %q mode %v (err %v), want a 0700 directory under %s", root, info.Mode(), err, temp)
	}
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := tmpslot.Root(temp); err == nil {
		t.Fatal("a root other users can open must be refused")
	}
}

func TestRootRefusesASymbolicLink(t *testing.T) {
	temp := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(temp, "v"+strconv.Itoa(os.Getuid()))); err != nil {
		t.Fatal(err)
	}
	if _, err := tmpslot.Root(temp); err == nil {
		t.Fatal("a root that is a symbolic link must be refused")
	}
}
