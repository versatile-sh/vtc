package app_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

const changeShards = 2

func changeProject(tests bool) string {
	split := `{by: gotest, local: shards, target: 1m, flags: "-count=1"}`
	if tests {
		split = `{by: gotest, local: shards, target: 1m, tests: true, flags: "-count=1"}`
	}
	return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: " + split + "\n"
}

func sleeper(pkg string) string {
	return "package " + pkg + `

import (
	"os"
	"strconv"
	"time"
)

func Sleep(name string, ms int) {
	f := 1.0
	if v := os.Getenv("CHG_" + name); v != "" {
		f, _ = strconv.ParseFloat(v, 64)
	}
	time.Sleep(time.Duration(float64(ms)*f) * time.Millisecond)
}
`
}

func changeTests(pkg string, tests ...string) string {
	b := "package " + pkg + "\n\nimport \"testing\"\n"
	for i := 0; i+1 < len(tests); i += 2 {
		b += "\nfunc " + tests[i] + "(t *testing.T) { Sleep(\"" + strings.TrimPrefix(tests[i], "Test") + "\", " + tests[i+1] + ") }\n"
	}
	return b
}

func changeRepo(t *testing.T, tests bool) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"go.mod": "module example.com/chg\n\ngo 1.21\n", "vtc.yml": changeProject(tests),
		"alpha/alpha_test.go": changeTests("alpha", "TestA1", "800", "TestA2", "800", "TestA3", "800", "TestA4", "800"),
		"alpha/old_test.go":   changeTests("alpha", "TestA0", "60"),
		"beta/beta_test.go":   changeTests("beta", "TestB1", "100"),
		"gamma/gamma_test.go": changeTests("gamma", "TestG1", "100"),
		"delta/delta_test.go": changeTests("delta", "TestD1", "100"),
		"zeta/zeta_test.go":   changeTests("zeta", "TestZ1", "60"),
	}
	for _, p := range []string{"alpha", "beta", "gamma", "delta", "zeta"} {
		files[p+"/sleep.go"] = sleeper(p)
	}
	writeTree(t, dir, files)
	commitAll(t, dir, ".vtc/\n")
	return dir
}

type cycleResult struct {
	plan    ci.Plan
	data    []byte
	check   string
	merge   string
	records []ci.Record
}

var sleepCall = regexp.MustCompile(`func (Test\w+)\(t \*testing\.T\) \{ Sleep\("(\w+)", (\d+)\) \}`)

func declaredSleeps(t *testing.T, dir string, envs []string) map[string]int64 {
	t.Helper()
	factor := map[string]float64{}
	for _, e := range envs {
		if name, v, ok := strings.Cut(strings.TrimPrefix(e, "CHG_"), "="); ok && strings.HasPrefix(e, "CHG_") {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				t.Fatal(err)
			}
			factor[name] = f
		}
	}
	out := map[string]int64{}
	files, err := filepath.Glob(filepath.Join(dir, "*", "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		pkg := chg + filepath.Base(filepath.Dir(file))
		for _, m := range sleepCall.FindAllStringSubmatch(string(src), -1) {
			ms, _ := strconv.ParseFloat(m[3], 64)
			if f, ok := factor[m[2]]; ok {
				ms *= f
			}
			out[pkg+" "+m[1]] = int64(ms)
			out[pkg] += int64(ms)
		}
	}
	return out
}

func pinShardTimes(t *testing.T, dir, path string, envs []string) {
	t.Helper()
	sleeps := declaredSleeps(t, dir, envs)
	f, err := timing.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, unit := range f.Units {
		ms, ok := sleeps[name]
		if !ok {
			continue
		}
		for i := range unit.Samples {
			unit.Samples[i].Milliseconds = ms
		}
	}
	for i := range f.Overhead {
		f.Overhead[i].Milliseconds = 20
	}
	f.Build = nil
	if err := timing.Write(path, f); err != nil {
		t.Fatal(err)
	}
}

func runCycle(t *testing.T, dir string, envs ...string) cycleResult {
	t.Helper()
	env := newEnv(t, dir, envs...)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards))
	data, err := os.ReadFile(filepath.Join(dir, ".vtc", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	shards := ciShardDirs(changeShards)
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
		pinShardTimes(t, dir, filepath.Join(dir, shards[i], ci.TimesFile), envs)
	}
	args := []string{"times", "merge", "--keep-plans", "2"}
	if _, err := os.Stat(filepath.Join(dir, ".vtc", "times.json")); err == nil {
		args = append(args, ".vtc/times.json")
	}
	merge := mustCLI(t, env, app.ExitOK, append(args, shards...)...)
	check := mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json"}, shards...)...)
	res := cycleResult{plan: readPlan(t, dir), data: data, check: check.stdout, merge: merge.stdout}
	for _, s := range shards {
		raw, err := os.ReadFile(filepath.Join(dir, s, ci.RecordFile))
		if err != nil {
			t.Fatal(err)
		}
		r, err := ci.ParseRecord(raw)
		if err != nil {
			t.Fatal(err)
		}
		res.records = append(res.records, r)
	}
	return res
}

func storedTimes(t *testing.T, dir string) timing.File {
	t.Helper()
	f, err := timing.Read(filepath.Join(dir, ".vtc", "times.json"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func ranCount(rs []ci.Record, pkg, test string) int {
	n := 0
	for _, r := range rs {
		ran := r.Ran()
		if test == "" {
			for _, p := range ran.Packages {
				if p == pkg {
					n++
				}
			}
			continue
		}
		for _, name := range ran.Tests[pkg] {
			if name == test {
				n++
			}
		}
	}
	return n
}

func planUnits(p ci.Plan) []string {
	var out []string
	for _, s := range p.Shards {
		out = append(out, s.Units...)
	}
	return out
}

const chg = "example.com/chg/"

func TestCITestChangesBetweenRunsArePlannedRunOnceAndForgotten(t *testing.T) {
	for _, mode := range []struct {
		name  string
		tests bool
	}{{"whole packages", false}, {"tests true", true}} {
		t.Run(mode.name, func(t *testing.T) {
			dir := changeRepo(t, mode.tests)

			first := runCycle(t, dir)
			if !first.plan.Even {
				t.Fatal("the first plan has no timings and must be labelled even")
			}

			env := newEnv(t, dir)
			mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards))
			again, err := os.ReadFile(filepath.Join(dir, ".vtc", "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards))
			repeat, err := os.ReadFile(filepath.Join(dir, ".vtc", "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(planRun.ReplaceAll(again, nil), planRun.ReplaceAll(repeat, nil)) || bytes.Equal(again, repeat) {
				t.Fatal("two plans from the same tree and timings must differ in the name of their run alone")
			}
			if p := readPlan(t, dir); mode.tests != slices.Equal(p.Cut, []string{chg + "alpha"}) {
				t.Fatalf("cut %v with tests %v", p.Cut, mode.tests)
			}
			for name, files := range map[string]map[string]string{
				"a test added to an existing file": {"alpha/alpha_test.go": changeTests("alpha", "TestA1", "800", "TestA2", "800", "TestA3", "800", "TestA4", "800", "TestA9", "50")},
				"a new test file":                  {"beta/added_test.go": changeTests("beta", "TestB9", "50")},
				"a new package":                    {"theta/theta_test.go": changeTests("theta", "TestT9", "50"), "theta/sleep.go": sleeper("theta")},
			} {
				t.Run(name+" after the plan is refused by the shard", func(t *testing.T) {
					old, _ := os.ReadFile(filepath.Join(dir, "alpha/alpha_test.go"))
					writeTree(t, dir, files)
					defer func() {
						_ = os.WriteFile(filepath.Join(dir, "alpha/alpha_test.go"), old, 0o644)
						_ = os.Remove(filepath.Join(dir, "beta/added_test.go"))
						_ = os.RemoveAll(filepath.Join(dir, "theta"))
					}()
					r := mustCLI(t, env, app.ExitUsage, "test", "--shard", "0", "--out", t.TempDir())
					if !strings.Contains(r.stderr, "shard 0 refused") || !strings.Contains(r.stderr, "tree:") {
						t.Fatalf("stderr:\n%s", r.stderr)
					}
				})
			}
			second := runCycle(t, dir)
			if second.plan.Even || second.plan.Generation != 2 {
				t.Fatalf("second plan: even %v generation %d", second.plan.Even, second.plan.Generation)
			}

			writeTree(t, dir, map[string]string{
				"alpha/alpha_test.go": changeTests("alpha", "TestA1", "800", "TestA2", "800", "TestA3", "800", "TestA5", "300"),
				"beta/beta_test.go":   changeTests("beta", "TestB1Renamed", "100"),
				"beta/more_test.go":   changeTests("beta", "TestB2", "100"),
				"gamma/gamma_test.go": changeTests("gamma", "TestG1", "100", "TestA4", "150"),
				"eta/eta_test.go":     changeTests("eta", "TestH1", "400"),
				"eta/sleep.go":        sleeper("eta"),
			})
			for _, gone := range []string{"zeta", "alpha/old_test.go"} {
				if err := os.RemoveAll(filepath.Join(dir, gone)); err != nil {
					t.Fatal(err)
				}
			}
			changed := runCycle(t, dir, "CHG_G1=10", "CHG_D1=10")
			p3 := changed.plan
			units := planUnits(p3)
			t.Run("added units are planned, estimated and run exactly once", func(t *testing.T) {
				if !slices.Contains(p3.Unknown, chg+"eta") || p3.EstimatesMS[chg+"eta"] <= 0 {
					t.Fatalf("the new package: unknown %v estimate %d", p3.Unknown, p3.EstimatesMS[chg+"eta"])
				}
				if ranCount(changed.records, chg+"eta", "") != 1 || ranCount(changed.records, chg+"eta", "TestH1") != 1 {
					t.Fatal("the new package did not run exactly once")
				}
				for _, c := range [][2]string{{"beta", "TestB2"}, {"alpha", "TestA5"}, {"beta", "TestB1Renamed"}, {"gamma", "TestA4"}} {
					if n := ranCount(changed.records, chg+c[0], c[1]); n != 1 {
						t.Fatalf("%s %s ran %d times, want 1", c[0], c[1], n)
					}
				}
				if !mode.tests {
					return
				}
				a5 := chg + "alpha TestA5"
				if !slices.Contains(units, a5) || !slices.Contains(p3.Unknown, a5) {
					t.Fatalf("the new test of the cut package is not planned as unknown: %v", p3.Unknown)
				}
				var sib []int64
				for _, s := range []string{"TestA1", "TestA2", "TestA3"} {
					sib = append(sib, p3.EstimatesMS[chg+"alpha "+s])
				}
				slices.Sort(sib)
				if p3.EstimatesMS[a5] != sib[1] {
					t.Fatalf("TestA5 estimated at %d, want %d, the median of its package's tests %v", p3.EstimatesMS[a5], sib[1], sib)
				}
			})
			t.Run("removed units are not planned and not demanded", func(t *testing.T) {
				for _, u := range units {
					if strings.HasPrefix(u, chg+"zeta") || strings.HasSuffix(u, " TestA0") || u == chg+"alpha TestA4" || strings.HasSuffix(u, " TestB1") {
						t.Fatalf("a removed or renamed unit is planned: %s", u)
					}
				}
				if !strings.Contains(changed.check, "PASS: every planned unit ran exactly once") {
					t.Fatalf("check:\n%s", changed.check)
				}
				if _, ok := storedTimes(t, dir).Units[chg+"zeta"]; !ok {
					t.Fatal("zeta was pruned after 1 plan without it, keep-plans is 2")
				}
			})

			afterThird := storedTimes(t, dir)
			fourth := runCycle(t, dir, "CHG_G1=10")
			p4 := fourth.plan
			t.Run("the next plan uses the real time of added units", func(t *testing.T) {
				if len(p4.Unknown) != 0 {
					t.Fatalf("still unknown after one run: %v", p4.Unknown)
				}
				if got := p4.EstimatesMS[chg+"eta"]; got < 350 {
					t.Fatalf("eta estimated at %d after it ran for 400ms", got)
				}
				if !mode.tests {
					return
				}
				a5 := chg + "alpha TestA5"
				got, ok := p4.EstimatesMS[a5]
				if !slices.Contains(p4.Cut, chg+"alpha") {
					d, _ := afterThird.Predict(a5)
					got, ok = d.Milliseconds(), true
				}
				if !ok || got < 250 || got > 500 {
					t.Fatalf("TestA5 estimated at %d after it ran for 300ms, want its real time, not the 800ms of its siblings", got)
				}
			})
			t.Run("a 10x growth is planned within one run, a spike for one plan only", func(t *testing.T) {
				if got := p4.EstimatesMS[chg+"gamma"]; got < 800 {
					t.Fatalf("gamma estimated at %d after one run 10x slower", got)
				}
				if got := p4.EstimatesMS[chg+"delta"]; got < 800 {
					t.Fatalf("delta estimated at %d: the unconfirmed outlier drives the next plan", got)
				}
			})
			t.Run("a unit no plan listed in the last keep-plans plans is pruned", func(t *testing.T) {
				st := storedTimes(t, dir)
				for _, u := range []string{chg + "zeta", chg + "zeta TestZ1", chg + "alpha TestA0", chg + "beta TestB1"} {
					if _, ok := st.Units[u]; ok {
						t.Fatalf("%s still stored after 2 plans without it", u)
					}
				}
				if !strings.Contains(fourth.merge, "pruned") || st.Plans != 4 {
					t.Fatalf("merge output %q plans %d", fourth.merge, st.Plans)
				}
			})

			fifth := runCycle(t, dir, "CHG_G1=1")
			p5 := fifth.plan
			t.Run("the spike is forgotten and the confirmed growth kept", func(t *testing.T) {
				if got := p5.EstimatesMS[chg+"delta"]; got > 300 {
					t.Fatalf("delta estimated at %d two runs after a single spike", got)
				}
				if got := p5.EstimatesMS[chg+"gamma"]; got < 800 {
					t.Fatalf("gamma estimated at %d after two 10x runs", got)
				}
			})
			sixth := runCycle(t, dir, "CHG_G1=1")
			seventh := runCycle(t, dir, "CHG_G1=1")
			eighth := runCycle(t, dir, "CHG_G1=1")
			mustCLI(t, newEnv(t, dir), app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards))
			t.Run("a 10x shrink is planned once it holds in 4 of the last 5 runs", func(t *testing.T) {
				for runs, p := range map[int]ci.Plan{1: sixth.plan, 2: seventh.plan, 3: eighth.plan} {
					if got := p.EstimatesMS[chg+"gamma"]; got < 800 {
						t.Fatalf("gamma estimated at %d after %d fast runs: a drop must hold in most recent runs first", got, runs)
					}
				}
				if got := readPlan(t, dir).EstimatesMS[chg+"gamma"]; got > 500 {
					t.Fatalf("gamma estimated at %d after four runs 10x faster", got)
				}
			})
		})
	}
}
