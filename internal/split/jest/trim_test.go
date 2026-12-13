package jest_test

import (
	"encoding/json"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/jest"
)

func TestTrimReportKeepsOnlyTheTestsItsGroupOwnsSoEveryTestIsReportedOnce(t *testing.T) {
	plan := jest.Plan{Cut: map[string][]string{"big.test.js": {"a", "b"}}}
	named := jest.Unit{File: "big.test.js", Tests: []string{"a"}, Pattern: "^(?:a)$"}
	rest := jest.Unit{File: "big.test.js", Tests: []string{"b"}, Pattern: "^(?!(?:a)$)"}
	raw := []byte(`{"numTotalTests":4,"numPendingTests":3,"numTodoTests":0,"numPassedTests":1,"testResults":[{"name":"/r/big.test.js","extra":1,"assertionResults":[` +
		`{"fullName":"a","status":"pending"},{"fullName":"b","status":"passed"},{"fullName":"c","status":"pending"},{"fullName":"skipped","status":"pending"}]}]}`)
	cases := []struct {
		unit jest.Unit
		want []string
	}{
		{named, []string{"a", "b"}},
		{rest, []string{"b", "c", "skipped"}},
	}
	for _, tc := range cases {
		out, err := jest.TrimReport(raw, plan.Owns(tc.unit))
		if err != nil {
			t.Fatal(err)
		}
		var rep struct {
			Total       int `json:"numTotalTests"`
			TestResults []struct {
				Extra            int `json:"extra"`
				AssertionResults []struct {
					FullName string `json:"fullName"`
				} `json:"assertionResults"`
			} `json:"testResults"`
		}
		if err := json.Unmarshal(out, &rep); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, a := range rep.TestResults[0].AssertionResults {
			got = append(got, a.FullName)
		}
		if len(got) != len(tc.want) || rep.Total != len(tc.want) || rep.TestResults[0].Extra != 1 {
			t.Fatalf("%s: kept %q (total %d), want %q", tc.unit.Pattern, got, rep.Total, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: kept %q, want %q", tc.unit.Pattern, got, tc.want)
			}
		}
	}
	if plan.Owns(jest.Unit{File: "small.test.js"}) != nil {
		t.Error("a whole file has an owner filter")
	}
}

func TestTrimJUnitDropsTheSkippedCasesAnotherGroupOwns(t *testing.T) {
	plan := jest.Plan{Cut: map[string][]string{"big.test.js": {"a", "b"}}}
	named := jest.Unit{File: "big.test.js", Tests: []string{"a"}, Pattern: "^(?:a)$"}
	raw := []byte(`<testsuites><testsuite name="big.test.js" tests="3" skipped="2">` +
		`<testcase classname="a" name="a" time="0.1"></testcase>` +
		`<testcase classname="b" name="b" time="0"><skipped/></testcase>` +
		`<testcase classname="c" name="c" time="0"><skipped/></testcase>` +
		`</testsuite></testsuites>`)
	out, err := jest.TrimJUnit(raw, plan.Owns(named))
	if err != nil {
		t.Fatal(err)
	}
	res, err := jest.ParseJUnit(t.TempDir(), out)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || len(res.Files[0].Tests) != 1 || res.Files[0].Tests[0].Name != "a" {
		t.Fatalf("trimmed JUnit %+v\n%s", res, out)
	}
	if _, err := jest.TrimJUnit([]byte("<not-junit"), plan.Owns(named)); err == nil {
		t.Error("a broken document was accepted")
	}
}
