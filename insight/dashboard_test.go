package insight_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/insight"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

func history4() []insight.Run {
	runs := past()
	runs[1].Results["unit#1"] = port.ShardResults{
		Times: map[string]time.Duration{"m/a": ms(6_000), "m/a TestBig": ms(4_200)},
		Tests: []port.TestResult{{Name: "m/a.TestBig", Package: "m/a", Result: "fail"}},
	}
	return append(runs, current())
}

func TestDashboardFollowsTestsAcrossRuns(t *testing.T) {
	d := insight.BuildDashboard(history4(), nil, 5)
	if len(d.Runs) != 4 || d.Runs[3].Name != "run-4" || d.Runs[3].HitRate != 0.25 || len(d.Runs[3].Shards) != 1 {
		t.Fatalf("run points %+v", d.Runs)
	}
	big := d.Tests[0]
	if big.Name != "m/a.TestBig" || big.Tool != insight.ToolGo || !slices.Equal(big.MS, []int64{4_000, 4_200, 3_900, 12_000}) || big.Failed != 1 || big.FlipRate != 0.667 {
		t.Fatalf("first series %+v, want m/a.TestBig flipping twice in 4 runs", big)
	}
	if small := d.Tests[1]; small.MS[0] != -1 || small.Runs != 1 {
		t.Fatalf("a test missing from earlier runs must read -1 there: %+v", small)
	}
	if d.Report.Run.Name != "run-4" || d.Report.History != 3 {
		t.Fatalf("the dashboard report is not the analysis of the last run: %+v", d.Report.Run)
	}
}

func TestHTMLIsSelfContainedAndHoldsNoSecret(t *testing.T) {
	var b bytes.Buffer
	if err := insight.WriteHTML(&b, insight.BuildDashboard(history4(), nil, 5)); err != nil {
		t.Fatal(err)
	}
	page := b.String()
	for _, bad := range []string{"https://", " src=", " href=", "@import", planted, "/*DATA*/"} {
		if strings.Contains(page, bad) {
			t.Fatalf("report.html holds %q: it must be one offline file without step commands", bad)
		}
	}
	if strings.Count(page, "</script>") != 2 || !strings.Contains(page, `"name":"m/a.TestBig"`) {
		t.Fatal("report.html does not carry its data in one closed script")
	}
}

func TestSummaryListsTheTopFindings(t *testing.T) {
	s := insight.Summary(analyze(), 2)
	if strings.Count(s, "\n| ") != 3 || !strings.Contains(s, "| slow-tests | m/a.TestBig, m/b.TestS1, m/b.TestS2 | 14.8s |") {
		t.Fatalf("summary:\n%s", s)
	}
	if !strings.Contains(insight.Summary(insight.Analyze(insight.Run{Report: schema.Report{Name: "x"}}, nil, nil, insight.Options{}), 3), "No finding") {
		t.Fatal("an empty summary must say so")
	}
}
