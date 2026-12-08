package gotest_test

import (
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/split/gotest"
)

const redirect = ` > "$SHINSOKU_RESULTS"`

func TestPlainAcceptsOnlyCommandsThatRunNothingButGoTest(t *testing.T) {
	for command, want := range map[string]bool{
		`go test ./...`: true,
		`go test -json -count=1 ./...` + redirect:                                                                    true,
		`go test -json -run '^(TestA|TestB)$' example.com/m/a` + redirect:                                            true,
		`go test -json -skip '^(TestA)$' example.com/m/a example.com/m/b` + redirect:                                 true,
		`{ s=0; go test -json a || s=$?; go test -json -run '^(T)$' b || s=$?; exit $s; }` + redirect:                true,
		`/opt/shinsoku go-test -json -count=1 ./...` + redirect:                                                      true,
		`'/opt/my tools/shinsoku' go-test -json -count=1 ./...` + redirect:                                           true,
		`{ s=0; /opt/shinsoku go-test -json a || s=$?; /opt/shinsoku go-test -json b || s=$?; exit $s; }` + redirect: true,
		`go go-test ./...`: false,
		`/opt/shinsoku go-test -json -exec ./wrap ./...`:  false,
		`/opt/shinsoku go-test ./... && rm -rf "$TMPDIR"`: false,
		`go vet ./...`:                                       false,
		`go test ./... && rm -rf "$TMPDIR"`:                  false,
		`echo x > "$TMPDIR/cfg"; go test ./...`:              false,
		`go test -run $(cat f) ./...`:                        false,
		`go test -exec ./wrap ./...`:                         false,
		`go test -toolexec=./wrap ./...`:                     false,
		`go test -run 'unclosed ./...`:                       false,
		`{ s=0; go test a || s=$?; rm b || s=$?; exit $s; }`: false,
		`{ s=0; go test a || s=$?; exit $s; } ; rm b`:        false,
		`sh '/tmp/run/steps/test#01.1.sh'`:                   false,
		`gotestsum -- -json ./...`:                           false,
	} {
		if got := gotest.Plain(command, redirect); got != want {
			t.Errorf("Plain(%q) = %v, want %v", command, got, want)
		}
	}
}

func TestPlainAcceptsEveryShardCommandAPlanBuilds(t *testing.T) {
	plan, err := newGo(t, newRunner(t)).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 2, Times: streamTimes(t), CutTests: true, Flags: "-json", Command: gotest.DefaultCommand + redirect})
	if err != nil {
		t.Fatal(err)
	}
	bins := map[int][]string{}
	quoted := false
	for _, sh := range plan.Shards {
		bins[sh.Bin] = append(bins[sh.Bin], sh.Command)
		quoted = quoted || strings.Contains(sh.Command, "'")
	}
	if !quoted {
		t.Fatalf("the plan cuts no test, so it proves nothing about quoted -run and -skip patterns: %+v", plan.Shards)
	}
	for bin, cmds := range bins {
		if c := gotest.Commands(cmds, redirect); !gotest.Plain(c, redirect) {
			t.Errorf("bin %d runs %q, which Plain refuses: its shard would get a new TMPDIR every run", bin, c)
		}
	}
}
