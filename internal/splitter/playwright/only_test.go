package playwright_test

import (
	"context"
	"slices"
	"testing"

	pw "github.com/versatile-sh/vtc/internal/split/playwright"
)

func TestPlanRunsOnlyTheSelectedTestsEvenWithNoTimeRecorded(t *testing.T) {
	l, err := pw.New(fake{list: listing(t)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.List(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	only := []string{got.Tests[0].ID, got.Tests[1].ID}
	sp, req := requestOf(t, step(2, nil), nil)
	req.Only = only
	plan, err := sp.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	all := slices.Sorted(slices.Values(plan.Units.All))
	if !plan.Balanced || !slices.Equal(all, slices.Sorted(slices.Values(only))) {
		t.Fatalf("plan %+v, want only %q by test list", plan, only)
	}
}
