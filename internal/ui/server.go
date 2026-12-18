package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/index.html web/app.css web/app.js web/css web/views
var web embed.FS

// App serves the pages and the JSON the pages read, from one Source.
type App struct {
	src    Source
	mu     sync.Mutex
	corpus *Corpus
}

// New returns the app over src; src.Now is the clock and must be set.
func New(src Source) *App {
	return &App{src: src}
}

func (a *App) now() time.Time { return a.src.Now() }

// Corpus returns the runs on disk, read again only when the records changed.
func (a *App) Corpus() (*Corpus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.corpus != nil && a.corpus.Version == Version(a.src.Root) {
		return a.corpus, nil
	}
	c, err := Load(a.src.Root, a.src.State)
	if err != nil {
		return nil, err
	}
	a.corpus = c
	return c, nil
}

// Findings returns the numbered findings of the corpus.
func (a *App) Findings() ([]Finding, error) {
	c, err := a.Corpus()
	if err != nil {
		return nil, err
	}
	return a.findingsOf(c)
}

// Prompt returns the prompt of finding n.
func (a *App) Prompt(n int) (Prompt, error) {
	c, err := a.Corpus()
	if err != nil {
		return Prompt{}, err
	}
	all, err := a.findingsOf(c)
	if err != nil {
		return Prompt{}, err
	}
	for _, f := range all {
		if f.N == n {
			return PromptFor(f, c, a.src.Project), nil
		}
	}
	return Prompt{}, errNotFound
}

var errNotFound = errors.New("not found")

type badRequestError string

func (b badRequestError) Error() string { return string(b) }

type view func(c *Corpus, r *http.Request) (any, error)

// Handler returns the routes of the app: the pages, GET /api/... for the screens and two POST routes that write the
// ledgers under .vtc/ui; it answers only requests addressed to a loopback host.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(web, "web")
	files := http.FileServerFS(static)
	mux.Handle("GET /", files)
	get := func(pattern string, v view) {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			c, err := a.Corpus()
			if err != nil {
				a.fail(w, r, err)
				return
			}
			doc, err := v(c, r)
			if err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON200(w, doc)
		})
	}
	get("/api/version", func(c *Corpus, _ *http.Request) (any, error) {
		return map[string]any{"version": c.Version, "runs": len(c.Runs)}, nil
	})
	get("/api/shell", a.shell)
	get("/api/overview", a.overview)
	get("/api/runs", a.runs)
	get("/api/runs/{ref}", a.run)
	get("/api/runs/{ref}/steps/{step}", a.step)
	get("/api/diagnose/{ref}/{step}", a.diagnose)
	get("/api/test", a.test)
	get("/api/flaky", a.flaky)
	get("/api/insights", a.insights)
	get("/api/agent", a.agent)
	get("/api/prs", a.prs)
	get("/api/prs/{branch...}", a.pr)
	get("/api/setup", a.setup)
	mux.HandleFunc("GET /api/insights/{n}/prompt.md", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			a.fail(w, r, badRequestError("finding number"))
			return
		}
		p, err := a.Prompt(n)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="prompt.md"`)
		http.ServeContent(w, r, "prompt.md", time.Time{}, strings.NewReader(p.Markdown))
	})
	mux.HandleFunc("POST /api/insights/{n}/ignore", a.post(a.ignore))
	mux.HandleFunc("POST /api/insights/{n}/handoff", a.post(a.handoff))
	return guard(mux)
}

func (a *App) post(fn func(r *http.Request, body map[string]any) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-VTC-UI") != "1" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		body := map[string]any{}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			a.fail(w, r, badRequestError("body must be a JSON object"))
			return
		}
		doc, err := fn(r, body)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON200(w, doc)
	}
}

func (a *App) finding(r *http.Request) (Finding, *Corpus, error) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		return Finding{}, nil, badRequestError("finding number")
	}
	c, err := a.Corpus()
	if err != nil {
		return Finding{}, nil, err
	}
	all, err := a.findingsOf(c)
	if err != nil {
		return Finding{}, nil, err
	}
	for _, f := range all {
		if f.N == n {
			return f, c, nil
		}
	}
	return Finding{}, nil, errNotFound
}

func (a *App) ignore(r *http.Request, body map[string]any) (any, error) {
	f, _, err := a.finding(r)
	if err != nil {
		return nil, err
	}
	ignored, _ := body["ignored"].(bool)
	if err := SetIgnored(a.src.State, f.Key, ignored); err != nil {
		return nil, err
	}
	return map[string]any{"finding": f.N, "ignored": ignored}, nil
}

func (a *App) handoff(r *http.Request, body map[string]any) (any, error) {
	f, c, err := a.finding(r)
	if err != nil {
		return nil, err
	}
	branch, _ := body["branch"].(string)
	branch = strings.TrimSpace(branch)
	if !branchName(branch) {
		return nil, badRequestError("branch is not a git branch name")
	}
	var base int64
	if run, ok := c.Get(strconv.Itoa(f.Last)); ok {
		base = run.WallMS
	}
	p := PromptFor(f, c, a.src.Project)
	h := Handoff{Finding: f.N, Key: f.Key, Branch: branch, BaselineMS: base, PromptSHA: p.SHA256, At: a.now().UTC()}
	if err := AddHandoff(a.src.State, h); err != nil {
		return nil, err
	}
	return h, nil
}

func (a *App) step(c *Corpus, r *http.Request) (any, error) {
	run, ok := c.Get(r.PathValue("ref"))
	if !ok {
		return nil, errNotFound
	}
	for _, sh := range run.Shards {
		if sh.Step == r.PathValue("step") {
			d, err := Step(a.src.Root, sh.Record, stepOfRecord(run, sh))
			if errors.Is(err, errNoStep) {
				return StepDetail{Step: sh.Step, Tests: []TestRun{}, Failures: []TestRun{}, Story: []LogLine{}}, nil
			}
			return d, err
		}
	}
	return nil, errNotFound
}

func stepOfRecord(run Run, sh Shard) string {
	if run.Kind == "shard" {
		return ""
	}
	return sh.Step
}

func writeJSON200(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func (a *App) fail(w http.ResponseWriter, r *http.Request, err error) {
	if a.src.Errors != nil && !errors.Is(err, errNotFound) && !errors.Is(err, errNoStep) {
		id := r.Header.Get("X-Request-ID")
		if !requestID.MatchString(id) {
			id = "-"
		}
		fmt.Fprintf(a.src.Errors, "vtc ui: %s %s %s: %v\n", id, r.Method, r.URL.Path, err)
	}
	writeErr(w, err)
}

var requestID = regexp.MustCompile(`^vtc-[0-9a-f]{1,8}$`)

func writeErr(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	var bad badRequestError
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, errNoStep):
		code = http.StatusNotFound
	case errors.As(err, &bad):
		code = http.StatusBadRequest
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

func loopbackHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackHost(r.Host) {
			http.Error(w, "vtc ui answers loopback hosts only", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// FlakyTests returns the tests vtc flaky names, or none when it cannot tell.
func (a *App) FlakyTests() []FlakyTest {
	if a.src.Flaky == nil {
		return []FlakyTest{}
	}
	fl, err := a.src.Flaky()
	if err != nil || fl == nil {
		return []FlakyTest{}
	}
	return fl
}

func (a *App) findingsOf(c *Corpus) ([]Finding, error) {
	return Findings(c, a.src.Project, a.src.State, a.now(), a.FlakyTests())
}

func branchName(b string) bool {
	return b != "" && b != "@" && len(b) <= 200 && !strings.HasPrefix(b, "-") && !strings.HasSuffix(b, "/") &&
		!strings.HasSuffix(b, ".") && !strings.HasSuffix(b, ".lock") && !strings.Contains(b, "..") &&
		!strings.Contains(b, "//") && !strings.Contains(b, "@{") && !strings.ContainsAny(b, " \t\n\r\\~^:?*[\x7f")
}
