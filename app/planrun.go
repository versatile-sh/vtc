package app

import "crypto/rand"

func newPlanRun(env Env) string {
	if run, _ := env.lookup("VTC_PLAN_RUN"); run != "" {
		return run
	}
	return rand.Text()
}
