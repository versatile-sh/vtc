package trace_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/trace"
)

const planted = "s3cr3t-planted-value"

func TestRedactHidesSecretShapedArguments(t *testing.T) {
	shell := "export TOKEN=" + planted + " && go test ./..."
	login := "curl https://u:" + planted + "@host/x"
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"sh", "-c", shell}, "sh -c <script " + strconv.Itoa(len(shell)) + " bytes>"},
		{[]string{"bash", "-lc", login}, "bash -lc <script " + strconv.Itoa(len(login)) + " bytes>"},
		{[]string{"git", "clone", "https://user:" + planted + "@example.test/r.git"}, "git clone https://[redacted]@example.test/r.git"},
		{[]string{"env", "API_TOKEN=" + planted, "go", "test"}, "env API_TOKEN=[redacted] go test"},
		{[]string{"tool", "--token=" + planted, "--password", planted, "-run=^TestA$"}, "tool --token=[redacted] --password [redacted] -run=^TestA$"},
		{[]string{"go", "test", "-count=1", "./app/..."}, "go test -count=1 ./app/..."},
	}
	for _, c := range cases {
		got := strings.Join(trace.Redact(c.args), " ")
		if strings.Contains(got, planted) || got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestTraceOfASecretShapedStepNeverHoldsTheSecret(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on this machine")
	}
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := trace.Open(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := trace.With(t.Context(), rec)
	script := "TOKEN=" + planted + " true https://u:" + planted + "@h/"
	_ = trace.Run(ctx, exec.Command("sh", "-c", script))
	m := trace.Begin(ctx)
	m.Detached([]string{"git", "push", "https://u:" + planted + "@h/r.git", "SECRET=" + planted}, nil)
	var summary bytes.Buffer
	if err := rec.Close("run", &summary); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(planted)) || strings.Contains(summary.String(), planted) {
		t.Fatalf("the trace holds a secret:\n%s\n%s", data, summary.String())
	}
	if !bytes.Contains(data, []byte(`"cmd":"sh -c true"`)) {
		t.Fatalf("the shell spawn lost its program name:\n%s", data)
	}
}
