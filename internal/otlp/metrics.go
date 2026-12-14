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
	run := attrs{}.str("vtc.run.kind", rec.Kind).str("vtc.gate", rec.Gate).str("vtc.task", rec.Task).str("vtc.status", rec.Status).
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
	n("vtc.run.duration", "ms", run, rec.WallMS)
	n("vtc.run.cpu", "ms", run, rec.CPUMS)
	n("vtc.run.peak_rss", "KiBy", run, rec.PeakRSSKiB)
	n("vtc.run.tests", "{test}", run, int64(len(rec.Tests)))
	n("vtc.run.tests.failed", "{test}", run, int64(failed))
	n("vtc.run.tests.flaky", "{test}", run, int64(flaky))
	n("vtc.cache.hits", "{package}", run, int64(rec.Cache.Hits))
	n("vtc.cache.misses", "{package}", run, int64(rec.Cache.Misses))
	n("vtc.cache.saved", "ms", run, rec.Cache.SavedMS)
	rate := rec.Cache.HitRate
	out = append(out, point{"vtc.cache.hit_rate", "1", dataPoint{Attributes: run, TimeUnixNano: at, AsDouble: &rate}})
	for _, s := range rec.Steps {
		a := attrs{}.str("vtc.run.kind", rec.Kind).str("vtc.gate", rec.Gate).str("vtc.step.id", s.ID).str("vtc.step.split_of", s.SplitOf).
			str("vtc.status", s.Status)
		n("vtc.step.duration", "ms", a, s.WallMS)
		n("vtc.step.cpu", "ms", a, s.CPUMS)
		n("vtc.step.peak_rss", "KiBy", a, s.PeakRSSKiB)
	}
	for _, t := range rec.Tests {
		a := attrs{}.str("vtc.gate", rec.Gate).str("vtc.step.id", t.Step).str("vtc.test.name", t.Name).str("code.namespace", t.Package).
			str("vtc.test.outcome", t.Outcome)
		n("vtc.test.duration", "ms", a, t.MS)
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
