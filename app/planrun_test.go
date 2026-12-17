package app_test

import (
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func TestJobsThatEachPlanMakeOnePlanWhenTheyNameTheRun(t *testing.T) {
	dir := skewRepo(t, skewProject, skewFiles)
	plan := func(environ ...string) string {
		t.Helper()
		mustCLI(t, newEnv(t, dir, environ...), app.ExitOK, "plan", "test", "--shards", "3")
		return readPlan(t, dir).Run
	}
	if a, b := plan("VTC_PLAN_RUN=42-linux"), plan("VTC_PLAN_RUN=42-linux"); a != "42-linux" || b != a {
		t.Errorf("two jobs of run 42 planned runs %q and %q", a, b)
	}
	if a, b := plan(), plan(); a == "" || a == b {
		t.Errorf("two plans without VTC_PLAN_RUN share the run %q and %q", a, b)
	}
}
