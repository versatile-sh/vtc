// Package otlp exports a run record to an OpenTelemetry collector as OTLP/HTTP JSON, built with the standard library;
// it is configured by the standard OTEL_* variables and is off unless an OTLP endpoint is set.
package otlp

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/runrec"
)

// DefaultTimeout bounds each export request when OTEL_EXPORTER_OTLP_TIMEOUT is not set.
const DefaultTimeout = 10 * time.Second

// BatchSize is the most spans or data points one request carries.
const BatchSize = 1000

const scopeName = "github.com/versatile-sh/vtc/internal/otlp"

// Config is where and how records are sent: an empty endpoint turns that signal off.
type Config struct {
	Traces  string
	Metrics string
	Headers map[string]http.Header
	Service string
	Timeout time.Duration
}

// FromEnv reads the OTEL_* variables of environ; ok is false when nothing is to be exported, and warn names a
// setting that turned the exporter off (gRPC, a disabled SDK) or was not understood.
func FromEnv(environ []string) (cfg Config, ok bool, warn string) {
	get := func(k string) string {
		for i := len(environ) - 1; i >= 0; i-- {
			if v, found := strings.CutPrefix(environ[i], k+"="); found {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	base := strings.TrimRight(get("OTEL_EXPORTER_OTLP_ENDPOINT"), "/")
	signal := func(name, path string) string {
		if v := get("OTEL_EXPORTER_OTLP_" + name + "_ENDPOINT"); v != "" {
			return v
		}
		if base != "" {
			return base + path
		}
		return ""
	}
	cfg = Config{Traces: signal("TRACES", "/v1/traces"), Metrics: signal("METRICS", "/v1/metrics"), Headers: map[string]http.Header{}, Service: "vtc", Timeout: DefaultTimeout}
	if cfg.Traces == "" && cfg.Metrics == "" {
		return Config{}, false, ""
	}
	if strings.EqualFold(get("OTEL_SDK_DISABLED"), "true") {
		return Config{}, false, ""
	}
	for _, name := range []string{"TRACES", "METRICS"} {
		if p := strings.ToLower(cmp.Or(get("OTEL_EXPORTER_OTLP_"+name+"_PROTOCOL"), get("OTEL_EXPORTER_OTLP_PROTOCOL"))); p == "grpc" {
			return Config{}, false, "OTLP over gRPC is not supported: set OTEL_EXPORTER_OTLP_PROTOCOL=http/json (vtc sends OTLP/HTTP JSON)"
		}
	}
	common := parseHeaders(get("OTEL_EXPORTER_OTLP_HEADERS"))
	for _, name := range []string{"TRACES", "METRICS"} {
		h := common.Clone()
		for k, v := range parseHeaders(get("OTEL_EXPORTER_OTLP_" + name + "_HEADERS")) {
			h[k] = v
		}
		cfg.Headers[name] = h
	}
	if s := get("OTEL_SERVICE_NAME"); s != "" {
		cfg.Service = s
	}
	if t := get("OTEL_EXPORTER_OTLP_TIMEOUT"); t != "" {
		ms, err := strconv.Atoi(t)
		if err != nil || ms <= 0 {
			warn = "OTEL_EXPORTER_OTLP_TIMEOUT is not a positive number of milliseconds: using 10000"
		} else {
			cfg.Timeout = time.Duration(ms) * time.Millisecond
		}
	}
	return cfg, true, warn
}

func parseHeaders(s string) http.Header {
	h := http.Header{}
	for _, pair := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		key, err1 := url.PathUnescape(strings.TrimSpace(k))
		value, err2 := url.PathUnescape(strings.TrimSpace(v))
		if err1 != nil || err2 != nil || key == "" {
			continue
		}
		h.Set(key, value)
	}
	return h
}

// Export sends rec as spans and metrics through client, each signal in batches of BatchSize, within cfg.Timeout per
// request; the error names the signal and the HTTP status or the failure class, never a header, host or port; a redirect is a failure.
func Export(ctx context.Context, client *http.Client, cfg Config, rec runrec.Record) error {
	var errs []string
	if cfg.Traces != "" {
		for _, body := range traceBodies(cfg, rec) {
			if err := post(ctx, client, cfg, "TRACES", cfg.Traces, body); err != nil {
				errs = append(errs, "traces: "+err.Error())
				break
			}
		}
	}
	if cfg.Metrics != "" {
		for _, body := range metricBodies(cfg, rec) {
			if err := post(ctx, client, cfg, "METRICS", cfg.Metrics, body); err != nil {
				errs = append(errs, "metrics: "+err.Error())
				break
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "; "))
}

func post(ctx context.Context, client *http.Client, cfg Config, signal, endpoint string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the endpoint is not a valid URL")
	}
	for k, v := range cfg.Headers[signal] {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Do(req)
	if err != nil {
		return errors.New(failureClass(err))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func isRefused(err error) bool {
	for _, target := range refused {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func failureClass(err error) string {
	var dns *net.DNSError
	var cert x509.UnknownAuthorityError
	var host x509.HostnameError
	switch {
	case errors.Is(err, context.DeadlineExceeded), isTimeout(err):
		return "timed out"
	case isRefused(err):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed"
	case errors.As(err, &dns):
		return "name lookup failed"
	case errors.As(err, &cert), errors.As(err, &host):
		return "TLS certificate not trusted"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "connection failed"
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

type anyValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	IntValue    *string  `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
}

type keyValue struct {
	Key   string   `json:"key"`
	Value anyValue `json:"value"`
}

type attrs []keyValue

func (a attrs) str(k, v string) attrs {
	if v == "" {
		return a
	}
	return append(a, keyValue{Key: k, Value: anyValue{StringValue: &v}})
}

func (a attrs) num(k string, v int64) attrs {
	s := strconv.FormatInt(v, 10)
	return append(a, keyValue{Key: k, Value: anyValue{IntValue: &s}})
}

func (a attrs) float(k string, v float64) attrs {
	return append(a, keyValue{Key: k, Value: anyValue{DoubleValue: &v}})
}

func (a attrs) flag(k string, v bool) attrs {
	return append(a, keyValue{Key: k, Value: anyValue{BoolValue: &v}})
}

type resource struct {
	Attributes attrs `json:"attributes"`
}

type scope struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

func resourceOf(cfg Config, rec runrec.Record) resource {
	return resource{Attributes: attrs{}.str("service.name", cfg.Service).str("service.version", rec.Version).str("vcs.ref.head.name", rec.Git.Branch).
		str("vcs.ref.head.revision", rec.Git.Commit)}
}

func nanos(t time.Time) string {
	return strconv.FormatInt(t.UnixNano(), 10)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func encode(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return buf.Bytes()
}

func chunks[T any](items []T) [][]T {
	var out [][]T
	for len(items) > BatchSize {
		out = append(out, items[:BatchSize])
		items = items[BatchSize:]
	}
	return append(out, items)
}
