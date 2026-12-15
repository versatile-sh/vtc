package app

import (
	"fmt"
	"strconv"

	"github.com/versatile-sh/vtc/internal/order"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type switchFlag struct{ set, on bool }

func (f *switchFlag) String() string {
	if f == nil || !f.set {
		return ""
	}
	return strconv.FormatBool(f.on)
}

func (f *switchFlag) Set(v string) error {
	on, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("parse error: use true or false")
	}
	f.set, f.on = true, on
	return nil
}

func (*switchFlag) IsBoolFlag() bool { return true }

func (f switchFlag) orElse(fallback bool) bool {
	if f.set {
		return f.on
	}
	return fallback
}

func recentRuns(root, gate string, n int) []runrec.Record {
	names := runrec.List(root)
	var out []runrec.Record
	for i := len(names) - 1; i >= 0 && len(out) < n; i-- {
		r, err := runrec.LoadOutcome(root, names[i])
		if err == nil && r.Gate == gate && r.Kind == runrec.KindRun {
			out = append(out, r.Record)
		}
	}
	return out
}

func failureFirst(env Env, gate string) (func(port.Step) int, bool) {
	history := order.FromRecords(recentRuns(env.store().Root, gate, order.Window), gate)
	if history.Empty() {
		return nil, false
	}
	return history.Score, true
}

func firstFailureSuffix(f *schema.Failure) string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf(", first failure at %s in %s", textDuration(f.AtMS), f.ID)
}
