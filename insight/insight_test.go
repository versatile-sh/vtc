package insight_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/insight"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

const planted = "s3cr3t-planted-value"

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

func shard(id string, wall, user int64) schema.StepRun {
	return schema.StepRun{
		ID: id, SplitOf: "unit", Splitter: "gotest", Status: schema.StatusPassed, WallMS: wall, UserCPUMS: user, PeakRSSKiB: 4096,
		Run: []string{"sh", "-c", "export TOKEN=" + planted + " && go test ./..."}, Results: "steps/" + id + ".json",
	}
}

func current() insight.Run {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return insight.Run{
		Report: schema.Report{Name: "run-4", Gate: "check", Status: schema.StatusPassed, Start: start, WallMS: 20_000,
			Steps: []schema.StepRun{shard("unit#1", 20_000, 15_000), shard("unit#2", 6_000, 200)}},
		Results: map[string]port.ShardResults{
			"unit#1": {Times: map[string]time.Duration{"m/a": ms(18_000), "m/a TestBig": ms(12_000), "m/a TestSmall": ms(1_000)},
				Packages: []port.TestResult{{Name: "m/a", Package: "m/a", Result: "pass"}}},
			"unit#2": {Times: map[string]time.Duration{
				"m/b": ms(6_000), "m/b TestS1": ms(1_400), "m/b TestS2": ms(1_400), "m/b TestS3": ms(1_400), "m/b TestS4": ms(1_400),
				"m/c": ms(3_000), "m/c TestOnly": ms(500)},
				Packages: []port.TestResult{{Name: "m/b", Result: "pass"}, {Name: "m/c", Result: "pass"}, {Name: "m/d", Result: "pass", Cached: true}}},
		},
	}
}

func past() []insight.Run {
	var out []insight.Run
	for i, big := range []int64{4_000, 4_200, 3_900} {
		out = append(out, insight.Run{
			Report:  schema.Report{Name: "run-" + string(rune('1'+i)), Gate: "check", Status: schema.StatusPassed, Steps: []schema.StepRun{shard("unit#1", 10_000, 9_000)}},
			Results: map[string]port.ShardResults{"unit#1": {Times: map[string]time.Duration{"m/a": ms(big + 2_000), "m/a TestBig": ms(big)}}},
		})
	}
	return out
}

func analyze() insight.Report {
	return insight.Analyze(current(), past(), []insight.Flaky{{Name: "m/b.TestS2", Failed: 1, Runs: 4, Source: "runs"}}, insight.Options{Top: 5})
}

func TestReportSchemaKeysAreStable(t *testing.T) {
	data, err := json.Marshal(analyze())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var got []string
	walk("", doc, &got)
	slices.Sort(got)
	want := []string{
		"cache", "cache.cached", "cache.hit_rate", "cache.packages",
		"findings", "findings.detail", "findings.evidence", "findings.fix", "findings.impact_ms", "findings.kind", "findings.subject",
		"flaky", "flaky.failed", "flaky.name", "flaky.runs", "flaky.source",
		"history_runs",
		"packages", "packages.ms", "packages.name", "packages.setup_ms", "packages.share", "packages.step", "packages.test_ms", "packages.tests",
		"profiles",
		"regressions", "regressions.ms", "regressions.name", "regressions.p75_ms", "regressions.samples", "regressions.spread",
		"run", "run.cpu_ms", "run.gate", "run.name", "run.peak_rss_kib", "run.start", "run.status",
		"run.steps", "run.steps.cpu_ms", "run.steps.id", "run.steps.peak_rss_kib", "run.steps.share", "run.steps.split_of", "run.steps.status", "run.steps.wall_ms",
		"run.test_ms", "run.wall_ms",
		"schema",
		"shards", "shards.imbalance", "shards.max_ms", "shards.mean_ms", "shards.shards", "shards.slowest", "shards.step", "shards.top_unit", "shards.top_unit_ms",
		"tests", "tests.history_ms", "tests.ms", "tests.name", "tests.package", "tests.share", "tests.step",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("report.json keys changed; bump insight.Schema and the README when they do:\ngot  %q\nwant %q", got, want)
	}
	if doc["schema"] != float64(insight.Schema) {
		t.Fatalf("schema %v, want %d", doc["schema"], insight.Schema)
	}
}

func walk(prefix string, v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			key := strings.TrimPrefix(prefix+"."+k, ".")
			*out = append(*out, key)
			if k != "evidence" {
				walk(key, child, out)
			}
		}
	case []any:
		if len(x) > 0 {
			walk(prefix, x[0], out)
		}
	}
}

func TestFindingsNameTheBottlenecksWithEvidenceAndFix(t *testing.T) {
	r := analyze()
	kinds := map[string]insight.Finding{}
	for _, f := range r.Findings {
		if f.Fix == "" || f.Detail == "" || len(f.Evidence) == 0 {
			t.Errorf("finding without evidence or fix: %+v", f)
		}
		kinds[f.Kind] = f
	}
	for kind, subject := range map[string]string{
		insight.KindSlowTests:      "m/a.TestBig, m/b.TestS1, m/b.TestS2",
		insight.KindDominantTest:   "m/a.TestBig",
		insight.KindSerialPackage:  "m/b",
		insight.KindSetupHeavy:     "m/c",
		insight.KindWaitBound:      "unit#2",
		insight.KindShardImbalance: "unit",
		insight.KindRegression:     "m/a.TestBig",
		insight.KindFlaky:          "m/b.TestS2",
	} {
		if kinds[kind].Subject != subject {
			t.Errorf("%s: subject %q, want %q (findings %+v)", kind, kinds[kind].Subject, subject, r.Findings)
		}
	}
	if len(r.Findings) != 8 || r.Findings[0].Kind != insight.KindSlowTests || r.Findings[7].Kind != insight.KindFlaky {
		t.Fatalf("findings are not ordered by the time at stake: %+v", r.Findings)
	}
	if g := r.Regressions; len(g) != 1 || g[0].P75MS != 4_200 || g[0].Samples != 3 {
		t.Fatalf("regressions %+v, want m/a.TestBig against a p75 of 4.2s over 3 runs", g)
	}
	if r.Cache != (insight.Cache{Packages: 4, Cached: 1, HitRate: 0.25}) {
		t.Fatalf("cache %+v", r.Cache)
	}
	if r.Tests[0].Name != "m/a.TestBig" || !slices.Equal(r.Tests[0].History, []int64{4_000, 4_200, 3_900}) {
		t.Fatalf("slowest test %+v, want m/a.TestBig with its history", r.Tests[0])
	}
}

func TestHintIsOneLineOnlyForRunsLongEnough(t *testing.T) {
	r := analyze()
	line, ok := insight.Hint(r)
	want := `shinsoku hint: 3 slow tests take 55% of the test time; run "shinsoku profile --last" for details`
	if !ok || line != want {
		t.Fatalf("hint %q %v, want %q", line, ok, want)
	}
	r.Run.WallMS = insight.HintFloorMS - 1
	if line, ok := insight.Hint(r); ok {
		t.Fatalf("a short run printed a hint: %q", line)
	}
}

func TestReportNeverHoldsStepCommandsOrEnvironment(t *testing.T) {
	r := analyze()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var md bytes.Buffer
	if err := insight.WriteMarkdown(&md, r); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(planted)) || bytes.Contains(md.Bytes(), []byte(planted)) || bytes.Contains(data, []byte("TOKEN")) {
		t.Fatalf("the report holds a step command:\n%s\n%s", data, md.String())
	}
	if !strings.Contains(md.String(), "### 1. slow-tests") || !strings.Contains(md.String(), "- Fix class: ") {
		t.Fatalf("report.md lacks the findings section:\n%s", md.String())
	}
}

func TestAnalyzeWithoutResultsStillReports(t *testing.T) {
	r := insight.Analyze(insight.Run{Report: schema.Report{Name: "empty"}}, nil, nil, insight.Options{})
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"packages":[]`, `"tests":[]`, `"shards":[]`, `"flaky":[]`, `"regressions":[]`, `"findings":[]`, `"steps":[]`, `"profiles":[]`} {
		if !bytes.Contains(data, []byte(key)) {
			t.Fatalf("an empty report must list %s, not null:\n%s", key, data)
		}
	}
}
