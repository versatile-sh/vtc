package ci_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

type subNode struct {
	Name []byte
	Kids []subNode
}

const patternProgram = `package p

import (
	"encoding/json"
	"os"
	"testing"
)

type node struct {
	Name []byte
	Kids []node
}

func runAll(t *testing.T, nodes []node) {
	for _, n := range nodes {
		t.Run(string(n.Name), func(t *testing.T) { runAll(t, n.Kids) })
	}
}

func TestBig(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("NODES"))
	if err != nil {
		t.Fatal(err)
	}
	var nodes []node
	if err := json.Unmarshal(data, &nodes); err != nil {
		t.Fatal(err)
	}
	runAll(t, nodes)
}

func TestBigger(t *testing.T) { t.Run("a", func(*testing.T) {}) }
`

var hardNames = []string{"", "", "a", "a", "a#01", "#00", "#01", "ab", "abc", "a b", "a_b", "A", "x/y", "x/z", "x", "/", "//", "/health", "/users", "/api/users", "/api/items", "tail/", "a//b",
	"(x)", "(", ")", "[", "]", "[a-z]+", "a|b", "|", "\\", "\\d", "\\/", "^", "$", "^$", "^a$", ".*", ".", "?", "+", "{1}", "é", "日本", "ﬁ", "\x00", "\u200b", " ", "　", "\xff",
	"\"q\"", "'s'", "`", "%d", "$HOME", "$(id)", "-", "--", "-run", "a\nb", "a\tb", "=== RUN", "TestBig", "#", "a#", "a#1", "a#001", "!", "*", "~", "&", ";"}

func patternBinary(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the command line of a shard goes through sh here")
	}
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m/p\n\ngo 1.21\n", "p_test.go": patternProgram} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "p.test")
	build := exec.CommandContext(t.Context(), "go", "test", "-c", "-o", bin, ".")
	build.Dir, build.Env = dir, append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

func namesRun(t *testing.T, bin, nodes, run, skip string) []string {
	t.Helper()
	words := []string{bin, "-test.v", "-test.run", run}
	if skip != "" {
		words = append(words, "-test.skip", skip)
	}
	for i, w := range words {
		words[i] = ci.Quote(w)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", strings.Join(words, " "))
	cmd.Env = append(os.Environ(), "NODES="+nodes)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("-run %q -skip %q: %v\n%s", run, skip, err, out)
	}
	var names []string
	for line := range strings.Lines(string(out)) {
		if name, ok := strings.CutPrefix(line, "=== RUN   "); ok {
			names = append(names, strings.TrimSuffix(name, "\n"))
		}
	}
	return names
}

func leavesOf(names []string) []string {
	parents := map[string]bool{}
	for _, n := range names {
		for i := len(n) - 1; i > 0; i-- {
			if n[i] == '/' {
				parents[n[:i]] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return parents[n] })
}

func streamOf(t *testing.T, names []string, length map[string]time.Duration) ci.Stream {
	t.Helper()
	var b bytes.Buffer
	at := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	emit := func(action, test string, elapsed time.Duration) {
		line, err := json.Marshal(map[string]any{"Time": at, "Action": action, "Package": "m/p", "Test": test, "Elapsed": elapsed.Seconds()})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(line, '\n'))
	}
	type open struct {
		name  string
		began time.Time
	}
	var stack []open
	closeTo := func(next string) {
		for len(stack) > 0 && !strings.HasPrefix(next, stack[len(stack)-1].name+"/") {
			top := stack[len(stack)-1]
			at = at.Add(length[top.name])
			emit("pass", top.name, at.Sub(top.began))
			stack = stack[:len(stack)-1]
		}
	}
	start := at
	for _, n := range names {
		closeTo(n)
		stack = append(stack, open{n, at})
		emit("run", n, 0)
	}
	closeTo("")
	fmt.Fprintf(&b, "{\"Action\":\"pass\",\"Package\":\"m/p\",\"Elapsed\":%f}\n", at.Sub(start).Seconds())
	s, err := ci.ReadStream(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func randomNodes(r *rand.Rand, depth int) []subNode {
	out := make([]subNode, 2+r.IntN(7))
	for i := range out {
		out[i].Name = []byte(hardNames[r.IntN(len(hardNames))])
		if depth > 1 && r.IntN(4) == 0 {
			out[i].Kids = randomNodes(r, depth-1)
		}
	}
	return out
}

func oneRoot(r *rand.Rand, nodes []subNode) []subNode {
	switch r.IntN(3) {
	case 0:
		for i := range nodes {
			nodes[i].Name = append([]byte("/api/"), nodes[i].Name...)
		}
		return nodes
	case 1:
		return []subNode{{Name: []byte(hardNames[r.IntN(len(hardNames))]), Kids: nodes}}
	}
	return oneRoot(r, []subNode{{Name: []byte("fixtures"), Kids: nodes}})
}

func TestEverySubtestNameRunsInExactlyOneShardByTestingsOwnMatcher(t *testing.T) {
	bin := patternBinary(t)
	nodes := filepath.Join(t.TempDir(), "nodes.json")
	all := make([]subNode, len(hardNames))
	for i, n := range hardNames {
		all[i].Name = []byte(n)
	}
	cutCases, deepCases := 0, 0
	const rounds = 160
	for round := range rounds + 1 {
		r := rand.New(rand.NewPCG(uint64(round), 17))
		list := all
		if round > 0 {
			if list = randomNodes(r, 3); round%2 == 0 {
				list = oneRoot(r, list)
			}
		}
		data, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nodes, data, 0o600); err != nil {
			t.Fatal(err)
		}
		truth := namesRun(t, bin, nodes, "^(TestBig)$", "")
		leaves := leavesOf(truth)
		length := map[string]time.Duration{}
		wall := time.Second
		for _, n := range leaves {
			length[n] = time.Duration(5+r.IntN(60)) * time.Second
			wall += length[n]
		}
		in := ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
			Declared: decl(map[string][]string{"m/p": {"TestBig", "TestBigger"}}), CutTests: true, Subtests: true, Shards: 1}
		first, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if in.Times, err = streamOf(t, truth, length).ShardTimes(first, 0, time.Unix(1, 0).UTC(), true, wall, nil, ci.Host{}); err != nil {
			t.Fatal(err)
		}
		if in.Times, err = timing.MergeFiles(in.Times); err != nil {
			t.Fatal(err)
		}
		in.Shards = 2 + r.IntN(4)
		p, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Subtests["m/p"]["TestBig"]) > 0 {
			cutCases++
		}
		if slices.ContainsFunc(p.Subtests["m/p"]["TestBig"], func(n string) bool { return strings.Contains(n, "/") }) {
			deepCases++
		}
		data, err = p.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		ran := map[string]int{}
		var commands []string
		var records []ci.Record
		for i := range p.Shards {
			invs, err := p.Invocations(i)
			if err != nil {
				t.Fatal(err)
			}
			var here []string
			for _, inv := range invs {
				run := inv.Run
				if run == "" {
					run = "."
				}
				names := slices.DeleteFunc(namesRun(t, bin, nodes, run, inv.Skip), func(n string) bool { return n == "TestBigger" || n == "TestBigger/a" })
				commands = append(commands, fmt.Sprintf("shard %d: -run %q -skip %q ran %q", i, run, inv.Skip, names))
				for _, n := range names {
					if slices.Contains(leaves, n) {
						ran[n]++
					}
				}
				here = append(here, names...)
			}
			rec := recordFor(p, ci.ID(data), i)
			s := streamOf(t, here, length)
			rec.Subtests = s.PlannedSubtests(p)
			rec.Tests = map[string][]ci.Result{"m/p": s.Tests["m/p"]}
			if slices.Contains(p.Shards[i].Units, "m/p TestBigger") || slices.Contains(p.Shards[i].Units, "m/p") {
				rec.Tests["m/p"] = append(rec.Tests["m/p"], ci.Result{Name: "TestBigger", Result: "pass"})
			}
			if len(p.Shards[i].Units) == 0 {
				rec.Packages, rec.Tests = nil, nil
			}
			records = append(records, rec)
		}
		for _, n := range leaves {
			if ran[n] != 1 {
				t.Errorf("round %d: %q ran in %d shards, want 1; the plan cuts TestBig into %q\n%s", round, n, ran[n], p.Subtests["m/p"]["TestBig"], strings.Join(commands, "\n"))
				break
			}
		}
		if v := ci.Check(p, ci.ID(data), records); !t.Failed() && !v.OK() {
			t.Errorf("round %d: every name ran once, yet the check fails: %v\n%s", round, v.Problems, strings.Join(commands, "\n"))
		}
		if t.Failed() && round > 8 {
			return
		}
	}
	if cutCases < rounds*3/4 || deepCases < rounds/4 {
		t.Fatalf("only %d of %d plans cut the test by subtest, %d of them below the first level, so the rest proves nothing", cutCases, rounds+1, deepCases)
	}
}
