package jest_test

import (
	"encoding/json"
	"testing"

	"github.com/versatile-sh/shinsoku/split/jest"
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
