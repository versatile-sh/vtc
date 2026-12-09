package app_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
)

const exportSecret = "exp0rt-s3cret-value"

type fakeCollector struct {
	mu      sync.Mutex
	paths   []string
	bodies  []string
	auth    []string
	status  int
	release chan struct{}
}

func (c *fakeCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	if c.release != nil {
		select {
		case <-r.Context().Done():
		case <-c.release:
		}
		return
	}
	c.mu.Lock()
	c.paths = append(c.paths, r.URL.Path)
	c.bodies = append(c.bodies, string(data))
	c.auth = append(c.auth, r.Header.Get("Authorization"))
	c.mu.Unlock()
	if c.status != 0 {
		w.WriteHeader(c.status)
	}
}

func secretProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	config := "version: 1\ngates:\n  check:\n    steps:\n      - id: ok\n        run: echo " + exportSecret + "\n        env: {API_TOKEN: " + exportSecret + "}\n"
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestARunExportsSpansAndMetricsWithoutSecrets(t *testing.T) {
	c := &fakeCollector{}
	srv := httptest.NewServer(c)
	defer srv.Close()
	env := newEnv(t, secretProject(t), "OTEL_EXPORTER_OTLP_ENDPOINT="+srv.URL, "OTEL_EXPORTER_OTLP_HEADERS=Authorization=Bearer%20"+exportSecret)
	r := cli(t, env, "run")
	if r.code != app.ExitOK || r.stderr != "" {
		t.Fatalf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if strings.Join(c.paths, " ") != "/v1/traces /v1/metrics" {
		t.Fatalf("requests %v", c.paths)
	}
	for i, body := range c.bodies {
		if strings.Contains(body, exportSecret) {
			t.Fatalf("%s carries a command or an environment value:\n%s", c.paths[i], body)
		}
		if c.auth[i] != "Bearer "+exportSecret {
			t.Fatalf("%s: Authorization %q", c.paths[i], c.auth[i])
		}
	}
	if !strings.Contains(c.bodies[0], `"name":"shinsoku run check"`) || !strings.Contains(c.bodies[1], `"shinsoku.step.duration"`) {
		t.Fatalf("traces:\n%s\nmetrics:\n%s", c.bodies[0], c.bodies[1])
	}
}

func TestTheExporterIsOffWithoutAnEndpointOrWhenDisabled(t *testing.T) {
	c := &fakeCollector{}
	srv := httptest.NewServer(c)
	defer srv.Close()
	dir := secretProject(t)
	for _, extra := range [][]string{{"OTEL_SERVICE_NAME=vtc", "OTEL_EXPORTER_OTLP_HEADERS=a=b"}, {"OTEL_EXPORTER_OTLP_ENDPOINT=" + srv.URL, "OTEL_SDK_DISABLED=true"}} {
		if r := cli(t, newEnv(t, dir, extra...), "run"); r.code != app.ExitOK || r.stderr != "" {
			t.Fatalf("%v: exit %d\n%s%s", extra, r.code, r.stdout, r.stderr)
		}
	}
	if len(c.paths) != 0 {
		t.Fatalf("the exporter was off and still sent %v", c.paths)
	}
}

func TestAFailingCollectorNeverChangesTheRun(t *testing.T) {
	failing := httptest.NewServer(&fakeCollector{status: http.StatusInternalServerError})
	defer failing.Close()
	release := make(chan struct{})
	hanging := httptest.NewServer(&fakeCollector{release: release})
	defer hanging.Close()
	defer close(release)
	dir := secretProject(t)
	for _, endpoint := range []string{failing.URL, hanging.URL, "http://127.0.0.1:1"} {
		start := time.Now()
		r := cli(t, newEnv(t, dir, "OTEL_EXPORTER_OTLP_ENDPOINT="+endpoint, "OTEL_EXPORTER_OTLP_TIMEOUT=200"), "run")
		if r.code != app.ExitOK || !strings.Contains(r.stderr, "warning: OpenTelemetry export failed") || strings.Contains(r.stdout, "OpenTelemetry") {
			t.Fatalf("%s: exit %d\nstdout:\n%s\nstderr:\n%s", endpoint, r.code, r.stdout, r.stderr)
		}
		if strings.Count(r.stderr, "\n") != 1 || strings.Contains(r.stderr, exportSecret) {
			t.Fatalf("%s: want one warning line:\n%s", endpoint, r.stderr)
		}
		if d := time.Since(start); d > 20*time.Second {
			t.Fatalf("%s: the run waited %v for the collector", endpoint, d)
		}
	}
}
