package ui

import (
	"net/http/httptest"
	"testing"
)

func setupChecks(t *testing.T, p Project, withFlaky bool) map[string]setupCheck {
	t.Helper()
	root, state := fixture(t)
	src := Source{Root: root, State: state, Project: p}
	if withFlaky {
		src.Flaky = func() ([]FlakyTest, error) { return []FlakyTest{}, nil }
	}
	a := New(src)
	c, _ := a.Corpus()
	doc, err := a.setup(c, httptest.NewRequest("GET", "/api/setup", nil))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]setupCheck{}
	for _, ch := range doc.(setupDoc).Checks {
		out[ch.ID] = ch
	}
	return out
}

func TestSetupChecksReportWhatIsPresentAndWarnAboutWhatIsMissing(t *testing.T) {
	ok := setupChecks(t, Project{DefaultBranch: "main", Config: "vtc.yml", Gates: []string{"check"}}, true)
	for _, id := range []string{"config", "git", "records", "branches", "flaky"} {
		if ok[id].State != "ok" {
			t.Fatalf("%s: %+v", id, ok[id])
		}
	}
	warn := setupChecks(t, Project{}, false)
	for _, id := range []string{"config", "git", "flaky"} {
		if warn[id].State != "warn" {
			t.Fatalf("%s: %+v", id, warn[id])
		}
	}
}
