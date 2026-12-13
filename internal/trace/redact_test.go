package trace_test

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
)

const planted = "s3cr3t-planted-value"

func TestRedactHidesSecretShapedArguments(t *testing.T) {
	shell := "export TOKEN=" + planted + " && go test ./..."
	login := "curl https://u:" + planted + "@host/x"
	cmdLine := "set TOKEN=" + planted + " && go test ./..."
	header := "Authorization: Bearer " + planted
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
		{[]string{"cmd", "/c", cmdLine}, "cmd /c <script " + strconv.Itoa(len(cmdLine)) + " bytes>"},
		{[]string{`C:\Windows\system32\cmd.exe`, "/s", "/c", "curl", "-H", header}, `C:\Windows\system32\cmd.exe /s /c <script 4 bytes> <script 2 bytes> <script ` + strconv.Itoa(len(header)) + " bytes>"},
		{[]string{"gpg", "--passphrase", planted}, "gpg --passphrase [redacted]"},
		{[]string{"tool", "--pass", planted}, "tool --pass [redacted]"},
		{[]string{"mysql", "-uroot", "-p" + planted}, "mysql -uroot -p[redacted]"},
		{[]string{"tool", "--password", "-" + planted}, "tool --password [redacted]"},
		{[]string{"go", "test", "-parallel", "4", "-pgo=auto", "./..."}, "go test -parallel 4 -pgo=auto ./..."},
		{[]string{"curl", "https://h/x?token=" + planted + "&page=2"}, "curl https://h/x?token=[redacted]&page=2"},
		{[]string{"curl", "https://h/o?X-Amz-Credential=" + planted + "&X-Amz-Signature=" + planted + "&sig=" + planted + "&v=1"}, "curl https://h/o?X-Amz-Credential=[redacted]&X-Amz-Signature=[redacted]&sig=[redacted]&v=1"},
		{[]string{"git", "clone", "https://u:" + planted + "@h/r.git?api_key=" + planted}, "git clone https://[redacted]@h/r.git?api_key=[redacted]"},
		{[]string{"curl", "-d", `{"password":"` + planted + `"}`, "https://h/"}, "curl -d [redacted] https://h/"},
		{[]string{"curl", `--data-raw={"k":"` + planted + `"}`}, "curl --data-raw=[redacted]"},
		{[]string{"curl", "--json", `{"token":"` + planted + `"}`}, "curl --json [redacted]"},
		{[]string{"curl", `-d{"k":"` + planted + `"}`}, "curl -d[redacted]"},
	}
	for _, c := range cases {
		got := strings.Join(trace.Redact(c.args), " ")
		if strings.Contains(got, planted) || got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestTraceOfASecretShapedStepNeverHoldsTheSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	rec, err := trace.Open(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	ctx := trace.With(t.Context(), rec)
	unix := []string{
		"TOKEN=" + planted + " true https://u:" + planted + "@h/",
		`TOKEN="abc ` + planted + `" true`,
		`true -H "Authorization: Bearer ` + planted + `"`,
		`echo "` + planted,
	}
	windows := []string{
		"set TOKEN=" + planted + " && rem https://u:" + planted + "@h/",
		`set "TOKEN=abc ` + planted + `" & rem`,
		`rem -H "Authorization: Bearer ` + planted + `"`,
		`rem "` + planted,
	}
	want := map[string]int{"sh -c true": 3, "sh -c": 1, "cmd /c rem": 3, "cmd /c": 1, "git": 1}
	native, shell, flag, prog := unix, "sh", "-c", "true"
	if runtime.GOOS == "windows" {
		native, shell, flag, prog = windows, "cmd", "/c", "rem"
	}
	for _, script := range native {
		_ = trace.Run(ctx, exec.Command(shell, flag, script))
	}
	want[shell+" "+flag+" "+prog] += 3
	want[shell+" "+flag]++
	m := trace.Begin(ctx)
	for _, script := range unix {
		m.Detached([]string{"sh", "-c", script}, nil)
	}
	for _, script := range windows {
		m.Detached([]string{"cmd", "/c", script}, nil)
	}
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
	got := map[string]int{}
	for _, m := range regexp.MustCompile(`"cmd":"([^"]*)"`).FindAllSubmatch(data, -1) {
		got[string(m[1])]++
	}
	if !maps.Equal(got, want) {
		t.Fatalf("a script spawn is named by its program only when the script reads cleanly, else by its shell and flag alone: got %v, want %v\n%s", got, want, data)
	}
}
