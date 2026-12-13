package otlp

import (
	"strconv"

	"github.com/versatile-sh/vtc/internal/runrec"
)

type dataPoint struct {
	Attributes   attrs    `json:"attributes"`
	TimeUnixNano string   `json:"timeUnixNano"`
	AsInt        *string  `json:"asInt,omitempty"`
	AsDouble     *float64 `json:"asDouble,omitempty"`
}

type gauge struct {
	DataPoints []dataPoint `json:"dataPoints"`
}

type metric struct {
	Name  string `json:"name"`
	Unit  string `json:"unit"`
	Gauge gauge  `json:"gauge"`
}

type scopeMetrics struct {
	Scope   scope    `json:"scope"`
	Metrics []metric `json:"metrics"`
}

type resourceMetrics struct {
	Resource     resource       `json:"resource"`
	ScopeMetrics []scopeMetrics `json:"scopeMetrics"`
}

type metricsRequest struct {
	ResourceMetrics []resourceMetrics `json:"resourceMetrics"`
}

type point struct {
	name, unit string
	dp         dataPoint
}

func points(rec runrec.Record) []point {
	at := nanos(rec.End)
	run := attrs{}.str("shinsoku.run.kind", rec.Kind).str("shinsoku.gate", rec.Gate).str("shinsoku.task", rec.Task).str("shinsoku.status", rec.Status).
		str("vcs.ref.head.name", rec.Git.Branch)
	var out []point
	n := func(name, unit string, a attrs, v int64) {
		s := strconv.FormatInt(v, 10)
		out = append(out, point{name, unit, dataPoint{Attributes: a, TimeUnixNano: at, AsInt: &s}})
	}
	failed, flaky := 0, len(rec.Flaky)
	for _, t := range rec.Tests {
		if t.Outcome == "fail" {
			failed++
		}
	}
	n("shinsoku.run.duration", "ms", run, rec.WallMS)
	n("shinsoku.run.cpu", "ms", run, rec.CPUMS)
	n("shinsoku.run.peak_rss", "KiBy", run, rec.PeakRSSKiB)
	n("shinsoku.run.tests", "{test}", run, int64(len(rec.Tests)))
	n("shinsoku.run.tests.failed", "{test}", run, int64(failed))
	n("shinsoku.run.tests.flaky", "{test}", run, int64(flaky))
	n("shinsoku.cache.hits", "{package}", run, int64(rec.Cache.Hits))
	n("shinsoku.cache.misses", "{package}", run, int64(rec.Cache.Misses))
	n("shinsoku.cache.saved", "ms", run, rec.Cache.SavedMS)
	rate := rec.Cache.HitRate
	out = append(out, point{"shinsoku.cache.hit_rate", "1", dataPoint{Attributes: run, TimeUnixNano: at, AsDouble: &rate}})
	for _, s := range rec.Steps {
		a := attrs{}.str("shinsoku.run.kind", rec.Kind).str("shinsoku.gate", rec.Gate).str("shinsoku.step.id", s.ID).str("shinsoku.step.split_of", s.SplitOf).
			str("shinsoku.status", s.Status)
		n("shinsoku.step.duration", "ms", a, s.WallMS)
		n("shinsoku.step.cpu", "ms", a, s.CPUMS)
		n("shinsoku.step.peak_rss", "KiBy", a, s.PeakRSSKiB)
	}
	for _, t := range rec.Tests {
		a := attrs{}.str("shinsoku.gate", rec.Gate).str("shinsoku.step.id", t.Step).str("shinsoku.test.name", t.Name).str("code.namespace", t.Package).
			str("shinsoku.test.outcome", t.Outcome)
		n("shinsoku.test.duration", "ms", a, t.MS)
	}
	return out
}

func metricBodies(cfg Config, rec runrec.Record) [][]byte {
	var out [][]byte
	res := resourceOf(cfg, rec)
	for _, batch := range chunks(points(rec)) {
		var ms []metric
		at := map[string]int{}
		for _, p := range batch {
			i, ok := at[p.name]
			if !ok {
				i = len(ms)
				at[p.name] = i
				ms = append(ms, metric{Name: p.name, Unit: p.unit})
			}
			ms[i].Gauge.DataPoints = append(ms[i].Gauge.DataPoints, p.dp)
		}
		out = append(out, encode(metricsRequest{ResourceMetrics: []resourceMetrics{{Resource: res, ScopeMetrics: []scopeMetrics{{Scope: scope{Name: scopeName, Version: rec.Version}, Metrics: ms}}}}}))
	}
	return out
}
