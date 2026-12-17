package otlp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/otlp"
	"github.com/versatile-sh/vtc/internal/runrec"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const planted = "0tlp-s3cret-value"

func record(tests int) runrec.Record {
	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	rep := schema.Report{Tool: "vtc", Version: "0.1.0", Name: "r1", Gate: "check", Git: &schema.Git{Head: "abc1234"}, Start: start, WallMS: 2_000, Status: schema.StatusFailed,
		Steps: []schema.StepRun{{ID: "test#1", SplitOf: "test", Splitter: "gotest", Status: schema.StatusFailed, WallMS: 1_500, StartOffsetMS: 100,
			Run: []string{"sh", "-c", "TOKEN=" + planted + " go test ./..."}, Reason: planted}}}
	got := port.ShardResults{Times: map[string]time.Duration{}}
	for i := range tests {
		name := "TestN" + strconv.Itoa(i)
		got.Tests = append(got.Tests, port.TestResult{Name: "m/a." + name, Result: "pass", Package: "m/a"})
		got.Times["m/a "+name] = time.Millisecond
	}
	got.Tests[0].Result = "fail"
	return runrec.Build(runrec.Input{ID: rep.Name, Kind: runrec.KindRun, Report: rep, Results: map[string]port.ShardResults{"test#1": got}, Branch: "main"})
}

type collector struct {
	mu      sync.Mutex
	bodies  map[string][]string
	headers []http.Header
	status  int
}

func (c *collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	if c.bodies == nil {
		c.bodies = map[string][]string{}
	}
	c.bodies[r.URL.Path] = append(c.bodies[r.URL.Path], string(data))
	c.headers = append(c.headers, r.Header.Clone())
	c.mu.Unlock()
	if c.status != 0 {
		w.WriteHeader(c.status)
	}
}

func TestFromEnvIsOffWithoutAnEndpoint(t *testing.T) {
	for _, environ := range [][]string{nil, {"OTEL_SERVICE_NAME=x", "OTEL_EXPORTER_OTLP_HEADERS=a=b"}, {"OTEL_EXPORTER_OTLP_ENDPOINT=http://c:4318", "OTEL_SDK_DISABLED=true"}} {
		if _, ok, warn := otlp.FromEnv(environ); ok || warn != "" {
			t.Errorf("%v: exporting %v, warning %q", environ, ok, warn)
		}
	}
}

func TestFromEnvReadsTheStandardVariables(t *testing.T) {
	cfg, ok, warn := otlp.FromEnv([]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://c:4318/", "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT=http://m:9/in",
		"OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20abc, x-team = core ", "OTEL_EXPORTER_OTLP_TRACES_HEADERS=x-team=traces",
		"OTEL_SERVICE_NAME=ci", "OTEL_EXPORTER_OTLP_TIMEOUT=250",
	})
	if !ok || warn != "" || cfg.Traces != "http://c:4318/v1/traces" || cfg.Metrics != "http://m:9/in" || cfg.Service != "ci" || cfg.Timeout != 250*time.Millisecond {
		t.Fatalf("%+v %v %q", cfg, ok, warn)
	}
	if cfg.Headers["TRACES"].Get("Authorization") != "Bearer abc" || cfg.Headers["TRACES"].Get("X-Team") != "traces" || cfg.Headers["METRICS"].Get("X-Team") != "core" {
		t.Fatalf("headers %v", cfg.Headers)
	}
	if _, ok, warn := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_ENDPOINT=http://c:4317", "OTEL_EXPORTER_OTLP_PROTOCOL=grpc"}); ok || !strings.Contains(warn, "gRPC") {
		t.Fatalf("grpc: exporting %v, warning %q", ok, warn)
	}
}

func TestExportSendsSpansAndMetricsAsOTLPJSONWithoutSecrets(t *testing.T) {
	c := &collector{}
	srv := httptest.NewServer(c)
	defer srv.Close()
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + srv.URL, "OTEL_EXPORTER_OTLP_HEADERS=api-key=" + planted})
	if err := otlp.Export(t.Context(), srv.Client(), cfg, record(3)); err != nil {
		t.Fatal(err)
	}
	if len(c.bodies["/v1/traces"]) != 1 || len(c.bodies["/v1/metrics"]) != 1 {
		t.Fatalf("requests %v", c.bodies)
	}
	for _, h := range c.headers {
		if h.Get("Content-Type") != "application/json" || h.Get("Api-Key") != planted {
			t.Fatalf("headers %v", h)
		}
	}
	for path, bodies := range c.bodies {
		if strings.Contains(bodies[0], planted) {
			t.Fatalf("%s carries a command or a header value:\n%s", path, bodies[0])
		}
	}
	var traces struct {
		ResourceSpans []struct {
			ScopeSpans []struct {
				Spans []struct {
					TraceID, SpanID, ParentSpanID, Name, StartTimeUnixNano, EndTimeUnixNano string
					Status                                                                  *struct{ Code int }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(c.bodies["/v1/traces"][0]), &traces); err != nil {
		t.Fatal(err)
	}
	spans := traces.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 5 || spans[0].Name != "vtc run check" || spans[1].ParentSpanID != spans[0].SpanID || spans[2].ParentSpanID != spans[1].SpanID {
		t.Fatalf("spans %+v: want the run, its step and the step's 3 tests", spans)
	}
	if len(spans[0].TraceID) != 32 || len(spans[0].SpanID) != 16 || spans[0].Status == nil || spans[0].Status.Code != 2 || spans[2].StartTimeUnixNano != spans[1].StartTimeUnixNano {
		t.Fatalf("root %+v test %+v", spans[0], spans[2])
	}
	for _, name := range []string{`"vtc.run.duration"`, `"vtc.step.peak_rss"`, `"vtc.test.duration"`, `"vtc.cache.hit_rate"`, `"asInt":"2000"`} {
		if !strings.Contains(c.bodies["/v1/metrics"][0], name) {
			t.Errorf("metrics lack %s:\n%s", name, c.bodies["/v1/metrics"][0])
		}
	}
}

func TestExportBatchesALargeSuite(t *testing.T) {
	c := &collector{}
	srv := httptest.NewServer(c)
	defer srv.Close()
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + srv.URL})
	if err := otlp.Export(t.Context(), srv.Client(), cfg, record(2*otlp.BatchSize+10)); err != nil {
		t.Fatal(err)
	}
	if len(c.bodies["/v1/traces"]) != 3 || len(c.bodies["/v1/metrics"]) != 3 {
		t.Fatalf("%d trace and %d metric requests, want 3 each", len(c.bodies["/v1/traces"]), len(c.bodies["/v1/metrics"]))
	}
}

func TestExportNamesAFailureWithoutTheEndpointOrHeaders(t *testing.T) {
	c := &collector{status: http.StatusInternalServerError}
	srv := httptest.NewServer(c)
	defer srv.Close()
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=" + srv.URL + "/t?token=" + planted, "OTEL_EXPORTER_OTLP_HEADERS=api-key=" + planted})
	err := otlp.Export(t.Context(), srv.Client(), cfg, record(1))
	if err == nil || !strings.Contains(err.Error(), "traces: HTTP 500") || strings.Contains(err.Error(), planted) {
		t.Fatalf("error %v", err)
	}
	cfg.Traces = "http://127.0.0.1:1/v1/traces?token=" + planted
	if err := otlp.Export(t.Context(), srv.Client(), cfg, record(1)); err == nil || strings.Contains(err.Error(), planted) {
		t.Fatalf("a closed port: %v", err)
	}
}

func TestExportGivesUpOnAHangingCollector(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_ENDPOINT=" + srv.URL, "OTEL_EXPORTER_OTLP_TIMEOUT=100"})
	start := time.Now()
	if err := otlp.Export(t.Context(), srv.Client(), cfg, record(1)); err == nil {
		t.Fatal("a hanging collector reported success")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the export waited %v for a hanging collector, bounded by 2 x 100ms", d)
	}
}

func TestFromEnvKeepsAPlusInAHeaderValue(t *testing.T) {
	c := &collector{}
	srv := httptest.NewServer(c)
	defer srv.Close()
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=" + srv.URL + "/v1/traces", "OTEL_EXPORTER_OTLP_HEADERS=x-key=a+b%20c"})
	if err := otlp.Export(t.Context(), srv.Client(), cfg, record(1)); err != nil {
		t.Fatal(err)
	}
	if got := c.headers[0].Get("x-key"); got != "a+b c" {
		t.Fatalf("header value %q, want %q", got, "a+b c")
	}
}

func TestExportNamesNoHostOrPortOnADialError(t *testing.T) {
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:1/v1/traces"})
	err := otlp.Export(t.Context(), &http.Client{}, cfg, record(1))
	if err == nil || err.Error() != "traces: connection refused" {
		t.Fatalf("error %v, want %q", err, "traces: connection refused")
	}
}

func TestExportRefusesARedirectAndReportsIt(t *testing.T) {
	var mu sync.Mutex
	paths := []string{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path == "/v1/traces" {
			http.Redirect(w, r, srv.URL+"/other", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	cfg, _, _ := otlp.FromEnv([]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=" + srv.URL + "/v1/traces", "OTEL_EXPORTER_OTLP_HEADERS=Authorization=" + planted})
	err := otlp.Export(t.Context(), srv.Client(), cfg, record(1))
	if err == nil || !strings.Contains(err.Error(), "traces: HTTP 307") {
		t.Fatalf("error %v, want HTTP 307", err)
	}
	if len(paths) != 1 {
		t.Fatalf("requests %v, want only the first", paths)
	}
}
