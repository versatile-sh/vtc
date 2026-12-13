// Package trace records where one shinsoku process spends its time: phase spans, child processes and state-file
// bytes, as JSON lines in a file named by --trace or VTC_TRACE; with no file every call is a no-op that allocates nothing.
package trace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Var is the environment variable that names the trace file.
const Var = "VTC_TRACE"

// Schema is the record format version written as "v" on every line.
const Schema = 1

type ctxKey struct{}

type frame struct {
	rec *Recorder
	id  uint64
}

// Recorder appends the records of one process to a trace file; it is safe for concurrent use.
type Recorder struct {
	now    func() time.Time
	mu     sync.Mutex
	f      *os.File
	path   string
	pid    int
	start  time.Time
	u0     usage
	ids    atomic.Uint64
	spans  []row
	spawns map[string]*tally
	notes  []attr
	err    error
}

type row struct {
	phase, name string
	wall, cpu   time.Duration
}

type tally struct {
	n         int
	wall, cpu time.Duration
}

type attr struct {
	key string
	str string
	num int64
	isN bool
}

// Open starts a recorder that appends to path, creating it and its folder when missing; now is the clock of every span.
func Open(path string, now func() time.Time) (*Recorder, error) {
	if path == "" {
		return nil, errors.New("trace: empty file name")
	}
	if now == nil {
		return nil, errors.New("trace: no clock")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &Recorder{now: now, f: f, path: path, pid: os.Getpid(), start: now(), u0: readUsage(), spawns: map[string]*tally{}}, nil
}

// With returns ctx carrying r as the root of every span and spawn below it; a nil r returns ctx unchanged.
func With(ctx context.Context, r *Recorder) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, &frame{rec: r})
}

// On reports whether ctx carries a recorder.
func On(ctx context.Context) bool {
	return from(ctx) != nil
}

func from(ctx context.Context) *frame {
	f, _ := ctx.Value(ctxKey{}).(*frame)
	return f
}

func (r *Recorder) since() time.Duration {
	return r.now().Sub(r.start)
}

// Span is one timed phase; a nil Span, which Start returns when tracing is off, ignores every call.
type Span struct {
	rec         *Recorder
	id, parent  uint64
	phase, name string
	start       time.Duration
	u0          usage
	attrs       []attr
}

// Start opens a span of phase named name under the span ctx carries and returns the context of its children.
func Start(ctx context.Context, phase, name string) (context.Context, *Span) {
	f := from(ctx)
	if f == nil {
		return ctx, nil
	}
	s := &Span{rec: f.rec, id: f.rec.ids.Add(1), parent: f.id, phase: phase, name: name, start: f.rec.since(), u0: readUsage()}
	return context.WithValue(ctx, ctxKey{}, &frame{rec: f.rec, id: s.id}), s
}

// Str sets a text attribute of the span.
func (s *Span) Str(key, value string) {
	if s == nil {
		return
	}
	s.attrs = append(s.attrs, attr{key: key, str: value})
}

// Int sets a number attribute of the span.
func (s *Span) Int(key string, value int64) {
	if s == nil {
		return
	}
	s.attrs = append(s.attrs, attr{key: key, num: value, isN: true})
}

// End closes the span and writes its record.
func (s *Span) End() {
	if s == nil {
		return
	}
	end, u := s.rec.since(), readUsage()
	cpu, child := u.self()-s.u0.self(), u.children()-s.u0.children()
	s.rec.write(spanRecord{
		V: Schema, Kind: "span", PID: s.rec.pid, ID: s.id, Parent: s.parent, Phase: s.phase, Name: s.name,
		StartUS: s.start.Microseconds(), EndUS: end.Microseconds(), WallUS: (end - s.start).Microseconds(),
		CPUUS: cpu.Microseconds(), ChildCPUUS: child.Microseconds(), RSSKiB: u.rssKiB, Attrs: attrMap(s.attrs),
	})
	s.rec.mu.Lock()
	s.rec.spans = append(s.rec.spans, row{phase: s.phase, name: s.name, wall: end - s.start, cpu: cpu + child})
	s.rec.mu.Unlock()
}

// Note sets a run-level number attribute, written on the run record when the recorder closes.
func Note(ctx context.Context, key string, value int64) {
	f := from(ctx)
	if f == nil {
		return
	}
	f.rec.mu.Lock()
	f.rec.notes = append(f.rec.notes, attr{key: key, num: value, isN: true})
	f.rec.mu.Unlock()
}

// File records that op ("read" or "write") moved the bytes of the file at path, measured by its size now.
func File(ctx context.Context, op, path string) {
	f := from(ctx)
	if f == nil {
		return
	}
	var size int64 = -1
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	f.rec.write(fileRecord{V: Schema, Kind: "file", PID: f.rec.pid, Parent: f.id, Op: op, Path: path, Bytes: size, AtUS: f.rec.since().Microseconds()})
}

// Close writes the run record of command and the end-of-run summary to w, then closes the file.
func (r *Recorder) Close(command string, w io.Writer) error {
	if r == nil {
		return nil
	}
	wall, u := r.since(), readUsage()
	r.mu.Lock()
	notes := attrMap(r.notes)
	r.mu.Unlock()
	if notes == nil {
		notes = map[string]any{}
	}
	notes["gomaxprocs"] = runtime.GOMAXPROCS(0)
	notes["numcpu"] = runtime.NumCPU()
	r.write(runRecord{
		V: Schema, Kind: "run", PID: r.pid, PPID: os.Getppid(), Command: command, GOOS: runtime.GOOS, StartUnixMS: r.start.UnixMilli(),
		WallUS: wall.Microseconds(), CPUUS: (u.self() - r.u0.self()).Microseconds(), ChildCPUUS: (u.children() - r.u0.children()).Microseconds(),
		RSSKiB: u.rssKiB, ChildRSSKiB: u.childRSSKiB, Attrs: notes,
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if w != nil {
		writeSummary(w, r.path, wall, u.self()-r.u0.self(), u.children()-r.u0.children(), u.rssKiB, u.childRSSKiB, r.spans, r.spawns)
	}
	err := r.f.Close()
	return errors.Join(r.err, err)
}

func (r *Recorder) write(v any) {
	line, err := json.Marshal(v)
	if err != nil {
		r.mu.Lock()
		r.err = errors.Join(r.err, err)
		r.mu.Unlock()
		return
	}
	line = append(line, '\n')
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.f.Write(line); err != nil && r.err == nil {
		r.err = err
	}
}

func attrMap(attrs []attr) map[string]any {
	if len(attrs) == 0 {
		return nil
	}
	m := make(map[string]any, len(attrs))
	for _, a := range attrs {
		if a.isN {
			m[a.key] = a.num
		} else {
			m[a.key] = a.str
		}
	}
	return m
}

// Take removes every VTC_TRACE entry from environ and returns the last value it held, so no child or input hash sees it.
func Take(environ []string) (string, []string) {
	path, found := "", false
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, Var+"="); ok {
			path, found = v, true
		}
	}
	if !found {
		return "", environ
	}
	out := make([]string, 0, len(environ)-1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, Var+"=") {
			out = append(out, kv)
		}
	}
	return path, out
}

type spanRecord struct {
	V          int            `json:"v"`
	Kind       string         `json:"kind"`
	PID        int            `json:"pid"`
	ID         uint64         `json:"id"`
	Parent     uint64         `json:"parent"`
	Phase      string         `json:"phase"`
	Name       string         `json:"name"`
	StartUS    int64          `json:"start_us"`
	EndUS      int64          `json:"end_us"`
	WallUS     int64          `json:"wall_us"`
	CPUUS      int64          `json:"cpu_us"`
	ChildCPUUS int64          `json:"child_cpu_us"`
	RSSKiB     int64          `json:"rss_kib"`
	Attrs      map[string]any `json:"attrs,omitempty"`
}

type spawnRecord struct {
	V        int    `json:"v"`
	Kind     string `json:"kind"`
	PID      int    `json:"pid"`
	ID       uint64 `json:"id"`
	Parent   uint64 `json:"parent"`
	Cmd      string `json:"cmd"`
	Args     string `json:"args"`
	StartUS  int64  `json:"start_us"`
	EndUS    int64  `json:"end_us"`
	WallUS   int64  `json:"wall_us"`
	UserUS   int64  `json:"user_us"`
	SysUS    int64  `json:"sys_us"`
	CPUUS    int64  `json:"cpu_us"`
	RSSKiB   int64  `json:"rss_kib"`
	Exit     int    `json:"exit"`
	Detached bool   `json:"detached,omitempty"`
	Error    string `json:"error,omitempty"`
}

type fileRecord struct {
	V      int    `json:"v"`
	Kind   string `json:"kind"`
	PID    int    `json:"pid"`
	Parent uint64 `json:"parent"`
	Op     string `json:"op"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	AtUS   int64  `json:"at_us"`
}

type runRecord struct {
	V           int            `json:"v"`
	Kind        string         `json:"kind"`
	PID         int            `json:"pid"`
	PPID        int            `json:"ppid"`
	Command     string         `json:"command"`
	GOOS        string         `json:"goos"`
	StartUnixMS int64          `json:"start_unix_ms"`
	WallUS      int64          `json:"wall_us"`
	CPUUS       int64          `json:"cpu_us"`
	ChildCPUUS  int64          `json:"child_cpu_us"`
	RSSKiB      int64          `json:"rss_kib"`
	ChildRSSKiB int64          `json:"child_rss_kib"`
	Attrs       map[string]any `json:"attrs"`
}
