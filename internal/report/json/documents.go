package json

// Documents returns a zero value of each document the reporter writes, keyed run, plan and compare, for their schema.
func Documents() map[string]any {
	return map[string]any{"run": run{}, "plan": plan{}, "compare": comparison{}}
}
