package trace_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
		{[]string{"curl", "-H", "Authorization: Bearer " + planted, "https://h/"}, "curl -H Authorization: [redacted] https://h/"},
		{[]string{"curl", "--header", "X-Api-Key: " + planted}, "curl --header X-Api-Key: [redacted]"},
		{[]string{"curl", "--header=Authorization: Bearer " + planted}, "curl --header=Authorization: [redacted]"},
		{[]string{"curl", "-HAuthorization:" + planted}, "curl -H[redacted]"},
		{[]string{"curl", "-u", "user:" + planted, "https://h/"}, "curl -u [redacted] https://h/"},
		{[]string{"curl", "--user=user:" + planted}, "curl --user=[redacted]"},
		{[]string{"curl", "-uuser:" + planted}, "curl -u[redacted]"},
		{[]string{"git", "-C", "dir", "-c", "http.extraHeader=Authorization: Bearer " + planted, "fetch"}, "git -C dir -c http.extraHeader=[redacted] fetch"},
		{[]string{"git", "-c", "credential.helper=" + planted, "fetch"}, "git -c <script " + strconv.Itoa(len("credential.helper="+planted)) + " bytes> fetch"},
		{[]string{"wget", "--no-verbose", "Authorization: Bearer " + planted}, "wget --no-verbose Authorization: [redacted]"},
		{[]string{"curl", "-HAuthorization:" + planted + "=="}, "curl -H[redacted]"},
		{[]string{"curl", "-HX-Custom:tok=" + planted}, "curl -H[redacted]"},
		{[]string{"curl", "-uuser:pa=" + planted}, "curl -u[redacted]"},
		{[]string{"curl", "-u", "user:pa=" + planted}, "curl -u [redacted]"},
		{[]string{"curl", "-H", "Authorization: Bearer " + planted + "=="}, "curl -H Authorization: [redacted]"},
		{[]string{"curl", "--header=Authorization: Basic " + planted + "=="}, "curl --header=Authorization: [redacted]"},
		{[]string{"git", "push", "-u", "origin", "main"}, "git push -u origin main"},
		{[]string{"go", "test", "-update", "./..."}, "go test -update ./..."},
	}
	for _, c := range cases {
		got := strings.Join(trace.Redact(c.args), " ")
		if strings.Contains(got, planted) || got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestTraceOfASecretShapedStepNeverHoldsTheSecret(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shell step needs sh")
	}
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := trace.Open(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := trace.With(t.Context(), rec)
	script := "TOKEN=" + planted + " true https://u:" + planted + "@h/"
	_ = trace.Run(ctx, exec.Command("sh", "-c", script))
	_ = trace.Run(ctx, exec.Command("sh", "-c", `TOKEN="abc `+planted+`" true`))
	_ = trace.Run(ctx, exec.Command("sh", "-c", `echo "`+planted))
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
	if bytes.Count(data, []byte(`"cmd":"sh -c true"`)) != 2 || !bytes.Contains(data, []byte(`"cmd":"sh -c"`)) {
		t.Fatalf("a shell spawn is named by its program only when the script reads cleanly, else by sh -c alone:\n%s", data)
	}
}
