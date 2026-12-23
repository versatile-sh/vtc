package app_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
)

func shardsOfCypress(t *testing.T, shards string) stoppable {
	t.Helper()
	files := standInFiles(t)
	files["vtc.yml"] = cypressYML
	dir, env := specProject(t, files)
	commitAll(t, dir, ".vtc/\nnode_modules/\n")
	s := stoppable{rerun: rerun{t: t, dir: dir, log: filepath.Join(t.TempDir(), "given")}}
	s.env = withEnv(env, "RUNNER_LOG="+s.log, "SLOW=", "DISPLAY=", "XVFB_DISPLAY_NUM=77")
	r := cli(t, s.env, "spec", "plan", "api", "--shards", shards, "--json")
	var err error
	if s.plan, err = spec.ParsePlan([]byte(r.stdout)); err != nil {
		t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
	}
	return s
}

func (s stoppable) meeting(processes string) (env app.Env, seen func() []beside) {
	s.t.Helper()
	dir := filepath.Join(s.t.TempDir(), "seen")
	return withEnv(s.env, "SEEN="+dir, "MEETS="+processes), func() (all []beside) {
		s.t.Helper()
		notes, err := os.ReadDir(dir)
		if err != nil {
			s.t.Fatal(err)
		}
		for _, note := range notes {
			var one beside
			raw, err := os.ReadFile(filepath.Join(dir, note.Name()))
			if err != nil || json.Unmarshal(raw, &one) != nil {
				s.t.Fatalf("%v in %s", err, raw)
			}
			all = append(all, one)
		}
		return all
	}
}

type beside struct {
	Specs                           []string
	Display, Home, Videos, Progress string
}

func (s stoppable) atOnce(shard int) (seen []int16) {
	s.t.Helper()
	times, err := timing.Read(filepath.Join(s.dir, s.record(shard), "times.json"))
	if err != nil || len(times.Units) != len(s.plan.Shards[shard].Specs) || len(times.Startup) != 1 {
		s.t.Fatalf("shard %d must keep the time of each spec and the one to start: %+v, %v", shard, times, err)
	}
	seen = append(seen, times.Startup[0].AtOnce)
	for _, unit := range times.Units {
		seen = append(seen, unit.Samples[0].AtOnce)
	}
	slices.Sort(seen)
	return slices.Compact(seen)
}

func (s stoppable) allRan() {
	s.t.Helper()
	if check := cli(s.t, s.env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec"); check.code != app.ExitOK || !strings.Contains(check.stdout, "every one of the 5 specs ran exactly once") {
		s.t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func TestShardsAtOnceKeepTheirFoldersDisplayLogAndTimesApart(t *testing.T) {
	s := shardsOfCypress(t, "2")
	env, seen := s.meeting("2")
	r := cli(t, withEnv(env, "NOISE=50"), "spec", "test", "--workers", "2")
	if r.code != app.ExitOK || strings.Count(r.stdout, ": PASS in ") != 2 {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	ran, displays, homes := seen(), map[string]bool{"": true, "77": true}, map[string]bool{"": true, os.Getenv("XDG_CONFIG_HOME"): true}
	if len(ran) != 2 {
		t.Fatalf("want two shards, got %+v", ran)
	}
	for _, one := range ran {
		shard := slices.IndexFunc(s.plan.Shards, func(p spec.PlannedShard) bool { return slices.Equal(p.Specs, one.Specs) })
		if shard < 0 {
			t.Fatalf("no shard holds %q", one.Specs)
		}
		dir := filepath.Join(s.dir, s.record(shard))
		if one.Videos != filepath.Join(dir, "results-files", "videos") || one.Progress != filepath.Join(dir, "progress.ndjson") {
			t.Errorf("shard %d writes outside its own folder: %+v", shard, one)
		}
		if displays[one.Display] || homes[one.Home] {
			t.Errorf("shard %d shares its display or the folder that Cypress builds in: %+v", shard, one)
		}
		displays[one.Display], homes[one.Home] = true, true
		log, err := os.ReadFile(filepath.Join(dir, "log.txt"))
		if err != nil || strings.Count(string(log), "noise of ") != 50*len(one.Specs) {
			t.Errorf("the log of shard %d must hold all that it wrote: %v\n%s", shard, err, log)
		}
		for i, other := range s.plan.Shards {
			if i != shard && strings.Contains(string(log), other.Specs[0]) {
				t.Errorf("the log of shard %d holds lines of shard %d\n%s", shard, i, log)
			}
		}
		got, rec := s.leftBy(shard)
		if !slices.Equal(slices.Sorted(slices.Values(got.Paths())), slices.Sorted(slices.Values(one.Specs))) || rec.Shard != shard || rec.ExitCode != app.ExitOK {
			t.Errorf("shard %d left %+v, %+v", shard, rec, got)
		}
		if kinds := s.atOnce(shard); !slices.Equal(kinds, []int16{2}) {
			t.Errorf("the times of shard %d must say that two ran at once, got %v", shard, kinds)
		}
	}
	s.allRan()

	r = cli(t, s.env, "spec", "test", "--shard", "1,0")
	if order := regexp.MustCompile(`shard \d of 2: PASS`).FindAllString(r.stdout, -1); r.code != app.ExitOK || !slices.Equal(order, []string{"shard 1 of 2: PASS", "shard 0 of 2: PASS"}) {
		t.Fatalf("without --workers the shards run one after the other, got %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for shard := range s.plan.Shards {
		if kinds := s.atOnce(shard); !slices.Equal(kinds, []int16{0}) {
			t.Errorf("shard %d ran alone, and its times say %v", shard, kinds)
		}
	}
	s.allRan()
}

func TestShardsAtOnceTellTheirResultsOneAfterTheOther(t *testing.T) {
	s := shardsOfCypress(t, "5")
	env, _ := s.meeting("5")
	r := cli(t, withEnv(env, "FAILS=every spec", "NOISE=3"), "spec", "test", "--workers", "9")
	if r.code != app.ExitFail || strings.Count(r.stdout, "| noise of ") != 15 {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	told, from := map[string]bool{}, ""
	for line := range strings.Lines(r.stdout) {
		if noise, ok := strings.CutPrefix(line, "| noise of "); ok {
			if from != "" && from != noise {
				t.Fatalf("lines of %q inside what is told of %q\n%s", noise, from, r.stdout)
			}
			from = noise
		}
		if head, _, ends := strings.Cut(line, " of 5: FAIL"); ends {
			shard, err := strconv.Atoi(strings.TrimPrefix(head, "shard "))
			if err != nil || s.plan.Shards[shard].Specs[0]+"\n" != from {
				t.Errorf("%q after the lines of %q", line, from)
			}
			told[head], from = true, ""
		}
	}
	if len(told) != 5 {
		t.Errorf("want the end of 5 shards, got %v\n%s", slices.Sorted(maps.Keys(told)), r.stdout)
	}
}

func TestAShardThatDiesLeavesTheOneBesideItAlone(t *testing.T) {
	s := shardsOfCypress(t, "2")
	env, _ := s.meeting("2")
	lost := s.plan.Shards[0].Specs
	r := cli(t, withEnv(env, "DIES="+lost[0]), "spec", "test", "--workers", "2")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "shard 0 of 2: FAIL") || !strings.Contains(r.stdout, "shard 1 of 2: PASS") {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	died, rec := s.leftBy(0)
	if rec.ExitCode == app.ExitOK || !died.Failed() && len(died.Problems) == 0 {
		t.Errorf("the shard that died must say so: %+v, %+v", rec, died)
	}
	if got, rec := s.leftBy(1); rec.ExitCode != app.ExitOK || len(got.Specs) != len(s.plan.Shards[1].Specs) || got.Failed() {
		t.Errorf("the other one must be complete: %+v, %+v", rec, got)
	}
	check := cli(t, s.env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec")
	if check.code != app.ExitFail || strings.Contains(check.stdout, "shard 1") || !strings.Contains(check.stdout, "shard 0") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}

func TestACancelLeavesTheRecordOfEveryShardAndARerunGoesOn(t *testing.T) {
	s := shardsOfCypress(t, "3")
	var slow []string
	for _, shard := range s.plan.Shards[:2] {
		slow = append(slow, shard.Specs[len(shard.Specs)-1])
	}
	s.env = withEnv(s.env, "SLOW="+strings.Join(slow, ","))
	attempt := []string{"spec", "test", "--workers", "2", "--earlier", ".vtc/earlier"}
	cmd, out := s.start(os.Args[0], attempt...)
	for shard, one := range slow {
		progress := filepath.Join(s.dir, s.record(shard), "progress.ndjson")
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
			if told, _ := os.ReadFile(progress); strings.Contains(string(told), `"spec":"`+one+`","status":"running"`) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not start\n%s", one, out)
			}
		}
	}
	began := time.Now()
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if took := time.Since(began); took > wellUnderGitHubsLimit || cmd.ProcessState.ExitCode() != app.ExitFail {
		t.Errorf("exit %d after %s\n%s", cmd.ProcessState.ExitCode(), took, out)
	}
	left := 0
	for i, shard := range s.plan.Shards {
		ended := shard.Specs[:len(shard.Specs)-1]
		if i == 2 {
			ended = nil
		}
		idle := shard.Specs[len(ended):]
		left += len(idle)
		got, rec := s.leftBy(i)
		if rec.ExitCode != app.ExitFail || len(got.Problems) != 0 || !slices.Equal(slices.Sorted(slices.Values(got.Paths())), slices.Sorted(slices.Values(ended))) || slices.ContainsFunc(got.Specs, spec.SpecResult.Failed) ||
			got.NotRun == nil || got.NotRun.Reason != "was cancelled" || !slices.Equal(got.NotRun.Specs, idle) {
			t.Errorf("shard %d: want %q as ended and %q as not run, got %+v, %+v", i, ended, idle, rec, got)
		}
		if want := "shard " + strconv.Itoa(i) + " of 3: FAIL (was cancelled, and did not run "; !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out)
		}
	}
	if err := os.Rename(filepath.Join(s.dir, ".vtc", "spec"), filepath.Join(s.dir, ".vtc", "earlier")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.log); err != nil {
		t.Fatal(err)
	}
	s.env = withEnv(s.env, "SLOW=")
	r := cli(t, s.env, attempt...)
	again, err := os.ReadFile(s.log)
	if err != nil || r.code != app.ExitOK || strings.Count(string(again), "\n") != left {
		t.Errorf("want a rerun of the %d specs that did not end, got %d, %v\n%s\n%s%s", left, r.code, err, again, r.stdout, r.stderr)
	}
	s.allRan()
}

const meetingConfig = `const fs = require('fs')
const path = require('path')
const note = (folder, name, text) => {
  const dir = path.join(__dirname, folder)
  fs.mkdirSync(dir, { recursive: true })
  fs.writeFileSync(path.join(dir, name), text)
  return fs.readdirSync(dir).length
}
module.exports = {
  video: false,
  e2e: {
    supportFile: 'support.js',
    specPattern: 'meet/*.cy.js',
    setupNodeEvents: (on) => {
      on('file:preprocessor', ({ filePath, outputPath }) => {
        fs.mkdirSync(path.dirname(outputPath), { recursive: true })
        fs.copyFileSync(filePath, outputPath)
        if (filePath.endsWith('support.js')) note('built', String(process.pid), outputPath)
        return outputPath
      })
      on('task', {
        meet: async (one) => {
          while (note('met', one.specs[0], JSON.stringify({ ...one, display: process.env.XVFB_DISPLAY_NUM })) < 2) {
            await new Promise((resolve) => setTimeout(resolve, 50))
          }
          return null
        },
      })
    },
  },
}
`

const meetingSpec = `it('runs while the spec of another shard runs', () => {
  const { name } = Cypress.spec
  cy.task('meet', { specs: [name], port: location.port, downloads: Cypress.config('downloadsFolder') }, { timeout: 120000 })
})
`

func TestCypressRunsTwoShardsAtOnceThatShareNothing(t *testing.T) {
	dir, env := cypressProject(t)
	s := stoppable{rerun: rerun{t: t, dir: dir, env: withEnv(env, "DISPLAY=", "XVFB_DISPLAY_NUM=77")}}
	for name, text := range map[string]string{"cypress.config.js": meetingConfig, "support.js": "", "meet/one.cy.js": meetingSpec, "meet/two.cy.js": meetingSpec,
		"vtc.yml": strings.Replace(cypressYML, `"tests/s*.spec"`, `"meet/*.cy.js"`, 1)} {
		s.put(name, text)
	}
	s.must("spec", "plan", "api", "--shards", "2")
	r := cli(t, s.env, "spec", "test", "--workers", "2")
	t.Logf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	if r.code != app.ExitOK {
		t.Fatal("both shards must pass")
	}
	notes := func(folder string) (all []string) {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(dir, folder))
		if err != nil || len(entries) != 2 {
			t.Fatalf("want a note of each shard in %s, got %v, %v", folder, entries, err)
		}
		for _, e := range entries {
			text, err := os.ReadFile(filepath.Join(dir, folder, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, string(text))
		}
		return all
	}
	if built := notes("built"); built[0] == built[1] {
		t.Errorf("both shards build the support file at %s", built[0])
	}
	var met [2]struct{ Port, Display, Downloads string }
	for i, note := range notes("met") {
		if err := json.Unmarshal([]byte(note), &met[i]); err != nil {
			t.Fatal(err)
		}
	}
	one, two := met[0], met[1]
	if one.Port == "" || one.Display == "" || one.Port == two.Port || one.Display == two.Display || one.Display == "77" || two.Display == "77" || one.Downloads == two.Downloads || !strings.Contains(one.Downloads, "/.vtc/spec/") {
		t.Errorf("each shard needs a port, a display and folders of its own: %+v and %+v", one, two)
	}
	for shard := range 2 {
		if times, err := timing.Read(filepath.Join(dir, s.record(shard), "times.json")); err != nil || len(times.Startup) != 1 || times.Startup[0].AtOnce != 2 {
			t.Errorf("the times of shard %d must say that two ran at once: %+v, %v", shard, times, err)
		}
	}
	if check := cli(t, s.env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec"); check.code != app.ExitOK || !strings.Contains(check.stdout, "every one of the 2 specs ran exactly once") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}
