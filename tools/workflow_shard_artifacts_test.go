package tools_test

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

var (
	yamlBlock  = regexp.MustCompile("(?ms)^```yaml\n(.*?)^```$")
	expression = regexp.MustCompile(`\$\{\{.*?\}\}`)
	vtcBuild   = regexp.MustCompile(`go build -o "\$RUNNER_TEMP/(\S+)" \./cmd/vtc`)
)

type artifactStep struct {
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

func (s artifactStep) uploads() string {
	if !strings.HasPrefix(s.Uses, "actions/upload-artifact@") {
		return ""
	}
	return expression.ReplaceAllString(s.With["name"], "0")
}

func (s artifactStep) downloads(name string) bool {
	if !strings.HasPrefix(s.Uses, "actions/download-artifact@") {
		return false
	}
	matched, err := path.Match(expression.ReplaceAllString(s.With["pattern"], "0"), name)
	return expression.ReplaceAllString(s.With["name"], "0") == name || err == nil && matched
}

type artifactJob struct {
	Needs yaml.Node      `yaml:"needs"`
	Steps []artifactStep `yaml:"steps"`
}

type artifactWorkflow struct {
	Jobs map[string]artifactJob `yaml:"jobs"`
}

func (w artifactWorkflow) isNeeded(id string) bool {
	for _, job := range w.Jobs {
		if slices.Contains(needsOf(job.Needs), id) {
			return true
		}
	}
	return false
}

func (w artifactWorkflow) isDownloaded(from, name string) bool {
	for id, job := range w.Jobs {
		if id != from && slices.ContainsFunc(job.Steps, func(s artifactStep) bool { return s.downloads(name) }) {
			return true
		}
	}
	return false
}

func (j artifactJob) leftBefore(download artifactStep) bool {
	return slices.ContainsFunc(j.Steps, func(s artifactStep) bool { return s.uploads() != "" && download.downloads(s.uploads()) })
}

func documentedWorkflows(t *testing.T) map[string]artifactWorkflow {
	t.Helper()
	texts := map[string]string{}
	examples, err := filepath.Glob("../examples/workflows/*.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range examples {
		texts[filepath.Base(f)] = read(t, f)
	}
	docs, err := filepath.Glob("../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(docs, "../README.md") {
		for i, m := range yamlBlock.FindAllStringSubmatch(read(t, f), -1) {
			if strings.HasPrefix(m[1], "jobs:\n") || strings.Contains(m[1], "\njobs:\n") {
				texts[fmt.Sprintf("%s, yaml block %d", filepath.Base(f), i+1)] = m[1]
			}
		}
	}
	out := map[string]artifactWorkflow{}
	for name, text := range texts {
		var w artifactWorkflow
		if err := yaml.Unmarshal([]byte(text), &w); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out[name] = w
	}
	if len(out) < 7 {
		t.Fatalf("found %d documented workflows: the scan did not reach the examples and the README", len(out))
	}
	return out
}

func TestADocumentedWorkflowDownloadsWhatItsJobsUpload(t *testing.T) {
	for file, w := range documentedWorkflows(t) {
		checked := 0
		for id, job := range w.Jobs {
			if !w.isNeeded(id) {
				continue
			}
			for _, step := range job.Steps {
				name := step.uploads()
				if name == "" {
					continue
				}
				checked++
				if !w.isDownloaded(id, name) {
					t.Errorf("%s: job %s uploads %s, which no job downloads", file, id, name)
				}
			}
		}
		if checked == 0 {
			t.Errorf("%s: no job uploads what another one needs", file)
		}
	}
}

func TestADocumentedCheckReadsTheFoldersItDownloaded(t *testing.T) {
	for file, w := range documentedWorkflows(t) {
		downloads := 0
		for id, job := range w.Jobs {
			for i, step := range job.Steps {
				if step.With["pattern"] == "" {
					continue
				}
				if job.leftBefore(step) {
					if !slices.ContainsFunc(job.Steps[i+1:], func(later artifactStep) bool { return strings.Contains(later.Run, "--earlier "+step.With["path"]) }) {
						t.Errorf("%s: job %s downloads what it left in an earlier attempt into %s, and no command after it takes that with --earlier", file, id, step.With["path"])
					}
					continue
				}
				downloads++
				want, why := step.With["path"]+"/"+step.With["pattern"], ""
				if slices.ContainsFunc(job.Steps, func(s artifactStep) bool { return strings.Contains(s.Run, " spec check ") }) {
					want, why = step.With["path"], ", because one artifact alone is unpacked without the folder of its name"
				}
				folders := regexp.MustCompile(`(` + regexp.QuoteMeta(step.With["path"]) + `(?:/[^\s"')]*)?)(?:[\s"')]|$)`)
				var got []string
				for _, later := range job.Steps[i+1:] {
					for _, m := range folders.FindAllStringSubmatch(later.Run, -1) {
						got = append(got, m[1])
					}
				}
				if len(got) == 0 || slices.ContainsFunc(got, func(g string) bool { return g != want }) {
					t.Errorf("%s: job %s downloads into %s and its commands read %q, want %s%s", file, id, step.With["path"], got, want, why)
				}
			}
		}
		if downloads != 1 {
			t.Errorf("%s: %d downloads of the shard artifacts, want one", file, downloads)
		}
	}
}

func TestARerunLeavesNoTwoArtifactsOfOneName(t *testing.T) {
	workflows := documentedWorkflows(t)
	own, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range own {
		var w artifactWorkflow
		if err := yaml.Unmarshal([]byte(read(t, f)), &w); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		workflows[f] = w
	}
	checked := 0
	for file, w := range workflows {
		for id, job := range w.Jobs {
			for _, step := range job.Steps {
				name := step.uploads()
				if name == "" || !w.isDownloaded(id, name) {
					continue
				}
				checked++
				if step.With["overwrite"] != "true" && !strings.Contains(step.With["name"], "github.run_attempt") {
					t.Errorf("%s: job %s uploads %s, and when it runs again a download may take the one of the earlier attempt: set overwrite: true, or put github.run_attempt in the name", file, id, name)
				}
			}
		}
	}
	if checked < 40 {
		t.Errorf("checked %d uploads: the scan did not reach the workflows", checked)
	}
}

func TestAnExampleBuildsVtcOnlyWhenTheCacheDoesNotHoldItsRef(t *testing.T) {
	builds := 0
	for file, w := range documentedWorkflows(t) {
		if filepath.Ext(file) != ".yml" {
			continue
		}
		for id, job := range w.Jobs {
			for i, step := range job.Steps {
				binary := vtcBuild.FindStringSubmatch(step.Run)
				if binary == nil {
					continue
				}
				builds++
				if !slices.ContainsFunc(job.Steps[:i], func(s artifactStep) bool {
					return strings.HasPrefix(s.Uses, "actions/cache@") && s.With["path"] == "${{ runner.temp }}/"+binary[1] &&
						strings.HasSuffix(s.With["key"], "-${{ env.VTC_REF }}") && step.If == "${{ steps."+s.ID+".outputs.cache-hit != 'true' }}"
				}) {
					t.Errorf("%s: job %s builds vtc in every run: look for it in the cache by VTC_REF first, and build it only when it is not there", file, id)
				}
			}
		}
	}
	if builds != 5 {
		t.Errorf("found %d builds of vtc in the examples, want one in each of the 5", builds)
	}
}

func exampleUploads(t *testing.T) map[string][]string {
	t.Helper()
	files := map[string][]string{}
	for file, w := range documentedWorkflows(t) {
		if filepath.Ext(file) != ".yml" {
			continue
		}
		for _, job := range w.Jobs {
			for _, step := range job.Steps {
				if name := step.uploads(); name != "" {
					files[name] = append(files[name], file)
				}
			}
		}
	}
	for _, of := range files {
		slices.Sort(of)
	}
	return files
}

func TestTheShardArtifactsOfAnExampleNameTheirSuite(t *testing.T) {
	files := exampleUploads(t)
	maps.DeleteFunc(files, func(name string, _ []string) bool { return !strings.Contains(name, "shard-0") })
	if len(files) < 4 {
		t.Fatalf("the examples upload the shards %v, want a name per suite", files)
	}
	for name, of := range files {
		if len(of) > 1 && !slices.Equal(of, []string{"go-matrix.yml", "jest-matrix.yml"}) {
			t.Errorf("%v all upload %s, so whoever reads the artifacts cannot tell the suites apart", of, name)
		}
	}
}

func TestTheCypressAndSpecExamplesShareNoArtifactName(t *testing.T) {
	checked := 0
	for name, of := range exampleUploads(t) {
		if !slices.Contains(of, "cypress-matrix.yml") && !slices.Contains(of, "spec-matrix.yml") {
			continue
		}
		if checked++; len(of) > 1 {
			t.Errorf("%v upload %s, so they clash when they are joined in one workflow", of, name)
		}
	}
	if checked < 6 {
		t.Errorf("checked %d artifact names of the two examples, want the binary, the plan and the shards of each", checked)
	}
}

func specShard(job artifactJob) (run artifactStep, after []artifactStep, ok bool) {
	i := slices.IndexFunc(job.Steps, func(s artifactStep) bool { return strings.Contains(s.Run, " spec test ") })
	if i < 0 {
		return artifactStep{}, nil, false
	}
	return job.Steps[i], job.Steps[i+1:], true
}

func TestTheRecordOfACancelledShardLeavesTheMachine(t *testing.T) {
	checked := 0
	for file, w := range documentedWorkflows(t) {
		for id, job := range w.Jobs {
			run, after, ok := specShard(job)
			if !ok {
				continue
			}
			checked++
			if !strings.HasPrefix(run.Run, "exec ") {
				t.Errorf("%s: job %s runs %q without exec, so the signal of GitHub ends at the shell", file, id, run.Run)
			}
			if up := slices.IndexFunc(after, func(s artifactStep) bool { return s.uploads() != "" }); up < 0 || after[up].If != "always()" {
				t.Errorf("%s: job %s does not upload its record with if: always(), so a cancelled shard loses it", file, id)
			}
		}
	}
	if checked < 2 {
		t.Errorf("checked %d jobs that run a shard, want those of cypress-matrix.yml and spec-matrix.yml", checked)
	}
}

func TestTheReadmeStopsTheWholeRunWithTwoLinesOfTheExamples(t *testing.T) {
	type stopping struct {
		Shard struct {
			Strategy struct {
				FailFast bool `yaml:"fail-fast"`
			} `yaml:"strategy"`
			artifactJob `yaml:",inline"`
		} `yaml:"shard"`
	}
	var told []string
	for _, m := range yamlBlock.FindAllStringSubmatch(read(t, "../README.md"), -1) {
		var s stopping
		if yaml.Unmarshal([]byte(m[1]), &s) == nil && s.Shard.Strategy.FailFast && len(s.Shard.Steps) == 1 {
			told = append(told, s.Shard.Steps[0].Run)
		}
	}
	for _, name := range []string{"cypress-matrix.yml", "spec-matrix.yml"} {
		run, _, ok := specShard(documentedWorkflows(t)[name].Jobs["shard"])
		if want := run.Run + " --max-failures 1"; !ok || !slices.Equal(told, []string{want}) {
			t.Errorf("the README stops the whole run with %q, and the shard job of %s would need %q", told, name, want)
		}
	}
}

func TestTheReadmeRunsTwoShardsInOneJobWithTheLinesOfTheExample(t *testing.T) {
	var told []artifactStep
	for _, m := range yamlBlock.FindAllStringSubmatch(read(t, "../README.md"), -1) {
		var s struct {
			Shard artifactJob `yaml:"shard"`
		}
		if yaml.Unmarshal([]byte(m[1]), &s) == nil && len(s.Shard.Steps) == 2 {
			told = append(told, s.Shard.Steps...)
		}
	}
	run, after, ok := specShard(documentedWorkflows(t)["cypress-matrix.yml"].Jobs["shard"])
	if !ok || len(after) == 0 || len(told) != 2 || told[0].Run != strings.Replace(run.Run, `"$SHARD"`, `"$SHARD" --workers 2`, 1) || told[1].If != after[0].If || told[1].With["path"]+"/${{ matrix.shard }}" != after[0].With["path"] {
		t.Errorf("the README changes the shard job to %+v, and the one of cypress-matrix.yml runs %q and then %+v", told, run.Run, after)
	}
}
