package jest_test

import (
	"testing"

	"github.com/versatile-sh/vtc/internal/split/jest"
)

func TestFoldReportsACutFileOnceWithTheStatusOfTheGroupThatRanEachTest(t *testing.T) {
	plan := jest.Plan{Cut: map[string][]string{"big.test.js": {"a", "b", "c"}}}
	one := jest.Results{Files: []jest.FileResult{
		report("big.test.js", jest.StatusPassed, ran("a"), skip("b"), skip("c")),
		report("small.test.js", jest.StatusPassed, ran("x")),
	}}
	two := jest.Results{Files: []jest.FileResult{
		report("big.test.js", jest.StatusFailed, skip("a"), jest.TestResult{Name: "b", Status: jest.StatusFailed}, skip("c")),
	}}
	got, err := plan.Fold([]jest.Results{one, two})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got[0].Files) != 2 || len(got[1].Files) != 0 {
		t.Fatalf("folded %+v", got)
	}
	big := got[0].Files[0]
	want := map[string]string{"a": jest.StatusPassed, "b": jest.StatusFailed, "c": jest.StatusPending}
	if big.Status != jest.StatusFailed || len(big.Tests) != 3 {
		t.Fatalf("big.test.js folded to %+v", big)
	}
	for _, test := range big.Tests {
		if test.Status != want[test.Name] {
			t.Errorf("%s: %s, want %s", test.Name, test.Status, want[test.Name])
		}
	}
	if len(one.Files[0].Tests) != 3 || one.Files[0].Tests[1].Status != jest.StatusPending {
		t.Error("Fold changed its input")
	}
}

func TestFoldFailsWhenATestOfACutFileRanInTwoGroups(t *testing.T) {
	plan := jest.Plan{Cut: map[string][]string{"big.test.js": {"a", "b"}}}
	one := jest.Results{Files: []jest.FileResult{report("big.test.js", jest.StatusPassed, ran("a"), skip("b"))}}
	two := jest.Results{Files: []jest.FileResult{report("big.test.js", jest.StatusPassed, ran("a"), ran("b"))}}
	if _, err := plan.Fold([]jest.Results{one, two}); err == nil {
		t.Fatal("a test that ran in two groups was folded without an error")
	}
}
