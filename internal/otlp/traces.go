package otlp

import (
	"cmp"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

const (
	spanKindInternal = 1
	statusError      = 2
)

type status struct {
	Code int `json:"code"`
}

type span struct {
	TraceID           string  `json:"traceId"`
	SpanID            string  `json:"spanId"`
	ParentSpanID      string  `json:"parentSpanId,omitempty"`
	Name              string  `json:"name"`
	Kind              int     `json:"kind"`
	StartTimeUnixNano string  `json:"startTimeUnixNano"`
	EndTimeUnixNano   string  `json:"endTimeUnixNano"`
	Attributes        attrs   `json:"attributes"`
	Status            *status `json:"status,omitempty"`
}

type scopeSpans struct {
	Scope scope  `json:"scope"`
	Spans []span `json:"spans"`
}

type resourceSpans struct {
	Resource   resource     `json:"resource"`
	ScopeSpans []scopeSpans `json:"scopeSpans"`
}

type tracesRequest struct {
	ResourceSpans []resourceSpans `json:"resourceSpans"`
}

func spans(rec runrec.Record) []span {
	trace := randomHex(16)
	root := span{TraceID: trace, SpanID: randomHex(8), Name: "vtc " + rec.Kind, Kind: spanKindInternal,
		StartTimeUnixNano: nanos(rec.Start), EndTimeUnixNano: nanos(rec.End), Status: failed(rec.Status)}
	root.Name += " " + cmp.Or(rec.Task, rec.Gate)
	root.Attributes = attrs{}.str("vtc.run.id", rec.ID).str("vtc.run.kind", rec.Kind).str("vtc.gate", rec.Gate).str("vtc.task", rec.Task).
		str("vtc.status", rec.Status).str("vtc.mode", rec.Mode).str("vcs.ref.head.revision", rec.Git.Commit).str("vcs.ref.head.name", rec.Git.Branch).
		str("vtc.git.tree", rec.Git.Tree).flag("vtc.git.dirty", rec.Git.Dirty).num("vtc.wall_ms", rec.WallMS).num("vtc.cpu_ms", rec.CPUMS).
		num("vtc.peak_rss_kib", rec.PeakRSSKiB).num("vtc.cache.hits", int64(rec.Cache.Hits)).num("vtc.cache.misses", int64(rec.Cache.Misses)).
		float("vtc.cache.hit_rate", rec.Cache.HitRate).num("vtc.cache.saved_ms_est", rec.Cache.SavedMS)
	if rec.Shard != nil {
		root.Attributes = root.Attributes.num("vtc.shard.index", int64(rec.Shard.Index)).num("vtc.shard.of", int64(rec.Shard.Of))
	}
	out := []span{root}
	steps, starts := map[string]span{}, map[string]time.Time{}
	for _, s := range rec.Steps {
		start := rec.Start.Add(time.Duration(s.StartOffsetMS) * time.Millisecond)
		sp := span{TraceID: trace, SpanID: randomHex(8), ParentSpanID: root.SpanID, Name: s.ID, Kind: spanKindInternal,
			StartTimeUnixNano: nanos(start), EndTimeUnixNano: nanos(start.Add(time.Duration(s.WallMS) * time.Millisecond)), Status: failed(s.Status),
			Attributes: attrs{}.str("vtc.step.id", s.ID).str("vtc.step.split_of", s.SplitOf).str("vtc.status", s.Status).
				num("vtc.exit_code", int64(s.ExitCode)).num("vtc.wall_ms", s.WallMS).num("vtc.cpu_ms", s.CPUMS).
				num("vtc.peak_rss_kib", s.PeakRSSKiB).num("vtc.estimate_ms", s.EstimateMS)}
		steps[s.ID], starts[s.ID] = sp, start
		out = append(out, sp)
	}
	for _, t := range rec.Tests {
		parent, ok := steps[t.Step]
		if !ok {
			continue
		}
		begin := starts[t.Step]
		sp := span{TraceID: trace, SpanID: randomHex(8), ParentSpanID: parent.SpanID, Name: t.Name, Kind: spanKindInternal,
			StartTimeUnixNano: parent.StartTimeUnixNano, EndTimeUnixNano: nanos(begin.Add(time.Duration(t.MS) * time.Millisecond)), Status: failed(t.Outcome),
			Attributes: attrs{}.str("vtc.test.name", t.Name).str("code.namespace", t.Package).str("vtc.test.outcome", t.Outcome).
				num("vtc.test.ms", t.MS).flag("vtc.test.cached", t.Cached).num("vtc.test.retries", int64(t.Retries)).
				str("vtc.test.flaky", t.Flaky).str("vtc.test.timing", "duration")}
		out = append(out, sp)
	}
	return out
}

func failed(outcome string) *status {
	switch outcome {
	case "failed", "fail", "timed-out", "cancelled", "build-failed":
		return &status{Code: statusError}
	}
	return nil
}

func traceBodies(cfg Config, rec runrec.Record) [][]byte {
	var out [][]byte
	res := resourceOf(cfg, rec)
	for _, batch := range chunks(spans(rec)) {
		out = append(out, encode(tracesRequest{ResourceSpans: []resourceSpans{{Resource: res, ScopeSpans: []scopeSpans{{Scope: scope{Name: scopeName, Version: rec.Version}, Spans: batch}}}}}))
	}
	return out
}
