// Package term drives a terminal for the interactive run view: raw mode, the alternate screen, keys, log tails and
// rate-limited redraws; it hears the scheduler as an observer and never changes what runs.
package term

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/versatile-sh/shinsoku/core/sched"
	"github.com/versatile-sh/shinsoku/core/tui"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// Console is the terminal the view takes over: raw mode with the function that restores it, and the size in cells.
type Console interface {
	Raw() (func() error, error)
	Size() (int, int, error)
}

// Config is what a Program needs; Tick paces log reads and redraws, Cancel cancels the run as an interrupt does.
// LogPath is the absolute path of a task's full log; Shown turns a path into the text the user sees.
type Config struct {
	In      io.Reader
	Out     io.Writer
	Console Console
	Now     port.Clock
	Tick    <-chan time.Time
	Resize  <-chan struct{}
	Cancel  func()
	Color   bool
	Lines   int
	Steps   []tui.Planned
	RunPath string
	LogPath func(id string) string
	Shown   func(path string) string
}

// Program is the interactive view of one run: feed it the scheduler's events and Run it on the terminal.
type Program struct {
	cfg   Config
	mu    sync.Mutex
	queue []tui.Event
	wake  chan struct{}
	notes bytes.Buffer
	open  []byte
	hook  func(tui.Event)
}

// New returns a program for a run of the given steps.
func New(cfg Config) *Program {
	if cfg.Shown == nil {
		cfg.Shown = func(p string) string { return p }
	}
	if cfg.LogPath == nil {
		cfg.LogPath = func(string) string { return "" }
	}
	return &Program{cfg: cfg, wake: make(chan struct{}, 1)}
}

func (p *Program) push(evs ...tui.Event) {
	p.mu.Lock()
	p.queue = append(p.queue, evs...)
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *Program) drain() []tui.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	evs := p.queue
	p.queue = nil
	return evs
}

// Started records a step start; with Finished it implements sched.Observer.
func (p *Program) Started(s port.Step) {
	p.push(tui.Started{ID: s.ID, SplitOf: s.SplitOf, Log: p.cfg.Shown(p.cfg.LogPath(s.ID)), At: p.cfg.Now()})
}

// Finished records a step end as the run record has it.
func (p *Program) Finished(r schema.StepRun) {
	log := ""
	if r.Status != schema.StatusSkipped || strings.HasSuffix(r.ID, sched.CheckSuffix) {
		log = p.cfg.Shown(p.cfg.LogPath(r.ID))
	}
	p.push(tui.Finished{ID: r.ID, SplitOf: r.SplitOf, Log: log, Status: r.Status, Reason: r.Reason, Wall: time.Duration(r.WallMS) * time.Millisecond})
}

// Ended records the end of the run; a passed run closes the view, any other keeps it open until q.
func (p *Program) Ended(status schema.Status, wall time.Duration) {
	p.push(tui.Ended{Status: status, Wall: wall})
}

// Splitter wraps the run's splitter so the view learns the shards of each split step when it is planned.
func (p *Program) Splitter(inner sched.Splitter) sched.Splitter {
	return splitter{p: p, inner: inner}
}

type splitter struct {
	p     *Program
	inner sched.Splitter
}

func (s splitter) Expand(ctx context.Context, step port.Step) ([]port.Step, error) {
	shards, err := s.inner.Expand(ctx, step)
	if err == nil {
		ids := make([]string, len(shards))
		for i, sh := range shards {
			ids[i] = sh.ID
		}
		s.p.push(tui.Expanded{ID: step.ID, Shards: ids})
	}
	return shards, err
}

func (s splitter) Check(ctx context.Context, step port.Step, shards []schema.StepRun) error {
	return s.inner.Check(ctx, step, shards)
}

// Write takes the run's own lines (split plans, notes): the view shows the last one and Replay prints them all later.
func (p *Program) Write(b []byte) (int, error) {
	p.mu.Lock()
	p.notes.Write(b)
	p.open = append(p.open, b...)
	var notes []tui.Event
	for {
		i := bytes.IndexByte(p.open, '\n')
		if i < 0 {
			break
		}
		notes = append(notes, tui.Note{Text: string(p.open[:i])})
		p.open = p.open[i+1:]
	}
	p.mu.Unlock()
	if len(notes) > 0 {
		p.push(notes...)
	}
	return len(b), nil
}

// Replay writes every line the run wrote through Write, for the normal screen once the view closed.
func (p *Program) Replay(w io.Writer) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err := w.Write(p.notes.Bytes())
	return err
}

// Run takes over the terminal until the view closes or ctx ends, and always restores it, on a panic too.
// A quit while the run is going cancels it and waits for Ended, so no step outlives the view.
func (p *Program) Run(ctx context.Context) (err error) {
	restore, err := p.cfg.Console.Raw()
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.WriteString(p.cfg.Out, leave)
		if rerr := restore(); rerr != nil && err == nil {
			err = rerr
		}
	}()
	if _, err := io.WriteString(p.cfg.Out, enter); err != nil {
		return err
	}
	width, height := p.size()
	st := tui.New(tui.Options{Start: p.cfg.Now(), Color: p.cfg.Color, Lines: p.cfg.Lines, RunPath: p.cfg.RunPath}, p.cfg.Steps)
	st = tui.Update(st, tui.Resized{Width: width, Height: height})
	follow := NewFollower()
	defer follow.Close()
	render := NewRenderer(p.cfg.Out)
	stop := make(chan struct{})
	defer close(stop)
	keys := p.readKeys(stop)
	cancelled := false
	apply := func(ev tui.Event) {
		if p.hook != nil {
			p.hook(ev)
		}
		switch e := ev.(type) {
		case tui.Started:
			follow.Add(e.ID, p.cfg.LogPath(e.ID))
		case tui.Finished:
			if e.Log != "" {
				follow.Finish(e.ID, p.cfg.LogPath(e.ID))
			}
		}
		st = tui.Update(st, ev)
	}
	if err := render.Draw(tui.View(st, width, height), p.cfg.Now()); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case k := <-keys:
			apply(tui.KeyPressed{Key: k})
		case <-p.wake:
			for _, ev := range p.drain() {
				apply(ev)
			}
		case <-p.cfg.Resize:
			width, height = p.size()
			render.Invalidate()
			apply(tui.Resized{Width: width, Height: height})
		case now := <-p.cfg.Tick:
			for _, c := range follow.Poll() {
				apply(tui.Output{ID: c.ID, Data: c.Data})
			}
			apply(tui.Tick{Now: now})
		}
		if st.Cancel() && !cancelled {
			cancelled = true
			p.cfg.Cancel()
		}
		if st.Quit() {
			return nil
		}
		if now := p.cfg.Now(); render.Due(now) {
			if err := render.Draw(tui.View(st, width, height), now); err != nil {
				return err
			}
		}
	}
}

func (p *Program) size() (int, int) {
	w, h, err := p.cfg.Console.Size()
	if err != nil || w <= 0 || h <= 0 {
		return 80, 24
	}
	return w, h
}

func (p *Program) readKeys(stop <-chan struct{}) <-chan tui.Key {
	out := make(chan tui.Key, 64)
	go func() {
		var d Decoder
		buf := make([]byte, 256)
		for {
			n, err := p.cfg.In.Read(buf)
			for _, k := range d.Feed(buf[:n]) {
				select {
				case out <- k:
				case <-stop:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return out
}
