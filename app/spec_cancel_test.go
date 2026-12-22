package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
)

const portableYML = `version: 1
gates:
  check:
    steps:
      - id: api
        run: sh tool.sh .vtc a.spec b.spec c.spec
        split:
          by: spec
          process: spec
          shards: 1
          files: ["*.spec"]
          command: sh tool.sh {results} {specs}
`

const portableTool = `if [ "$2" = b.spec ] && [ ! -e .vtc/go ]; then
  echo "$2" > .vtc/started
  while [ ! -e .vtc/go ]; do sleep 0.1; done
fi
printf '<testsuite name="%s" file="%s"><testcase name="t" time="0.01"/></testsuite>\n' "$2" "$2" > "$1/junit.xml"
`

func TestAShardThatIsCancelledLeavesItsRecordOnEverySystem(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, ".vtc", name) }
	for name, text := range map[string]string{"vtc.yml": portableYML, "tool.sh": portableTool, "a.spec": "a\n", "b.spec": "b\n", "c.spec": "c\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, dir, ".vtc/\n")
	env := newEnv(t, dir, "GITHUB_RUN_ATTEMPT=")
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer alarm(t, "a cancelled spec test").Stop()
	var out bytes.Buffer
	ended := make(chan int, 1)
	go func() {
		ended <- app.Run(ctx, env, []string{"spec", "test", "--shard", "0", "--earlier", ".vtc/none"}, &out, &out)
	}()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(at("started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second spec did not start")
		}
	}
	cancel()
	code := <-ended
	if err := os.WriteFile(at("go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const want = "shard 0 was cancelled, and did not run 2 specs (b.spec, c.spec)"
	check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec/0")
	if code != app.ExitFail || check.code != app.ExitFail || !strings.Contains(check.stdout, "1 passed") || !strings.Contains(check.stdout, want) {
		t.Fatalf("want exit 1 and %q, got %d\n%s\ncheck: %d\n%s%s", want, code, out.String(), check.code, check.stdout, check.stderr)
	}

	r := cli(t, env, "spec", "test", "--shard", "0", "--earlier", ".vtc/spec/0", "--out", ".vtc/again")
	check = cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/again")
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "1 of 3 specs passed in an earlier attempt") || check.code != app.ExitOK {
		t.Errorf("want a rerun of two specs that completes the shard, got %d\n%s%s\ncheck: %d\n%s%s", r.code, r.stdout, r.stderr, check.code, check.stdout, check.stderr)
	}
}
