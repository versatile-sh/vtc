package trace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const argsLimit = 160

// Run runs cmd like cmd.Run and records it as a spawn of the span ctx carries.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	m := Begin(ctx)
	err := cmd.Run()
	m.Done(cmd, err)
	return err
}

// Output runs cmd like cmd.Output and records it as a spawn of the span ctx carries.
func Output(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	m := Begin(ctx)
	out, err := cmd.Output()
	m.Done(cmd, err)
	return out, err
}

// CombinedOutput runs cmd like cmd.CombinedOutput and records it as a spawn of the span ctx carries.
func CombinedOutput(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	m := Begin(ctx)
	out, err := cmd.CombinedOutput()
	m.Done(cmd, err)
	return out, err
}

// Mark is the start of one child process run outside Run; the zero Mark, which Begin returns when tracing is off, records nothing.
type Mark struct {
	rec    *Recorder
	parent uint64
	start  time.Duration
}

// Begin marks the start of a child process of the span ctx carries.
func Begin(ctx context.Context) Mark {
	f := from(ctx)
	if f == nil {
		return Mark{}
	}
	return Mark{rec: f.rec, parent: f.id, start: f.rec.since()}
}

// Done records cmd, which has exited (or failed to start with err), with its wall, CPU and peak RSS from wait4.
func (m Mark) Done(cmd *exec.Cmd, err error) {
	if m.rec == nil {
		return
	}
	m.record(cmd.Path, cmd.Args, cmd.ProcessState, err, false)
}

// Detached records a child process started with args that shinsoku never waits for.
func (m Mark) Detached(args []string, err error) {
	if m.rec == nil || len(args) == 0 {
		return
	}
	m.record(args[0], args, nil, err, true)
}

func (m Mark) record(path string, args []string, ps *os.ProcessState, err error, detached bool) {
	end := m.rec.since()
	rec := spawnRecord{V: Schema, Kind: "spawn", PID: m.rec.pid, ID: m.rec.ids.Add(1), Parent: m.parent, Cmd: command(path, args), Args: summary(args),
		StartUS: m.start.Microseconds(), EndUS: end.Microseconds(), WallUS: (end - m.start).Microseconds(), Exit: -1, Detached: detached}
	var cpu time.Duration
	switch {
	case ps != nil:
		user, sys := ps.UserTime(), ps.SystemTime()
		cpu = user + sys
		rec.UserUS, rec.SysUS, rec.CPUUS, rec.RSSKiB, rec.Exit = user.Microseconds(), sys.Microseconds(), cpu.Microseconds(), childRSSKiB(ps), ps.ExitCode()
	case err != nil:
		rec.Error = err.Error()
	case detached:
		rec.Exit = 0
	}
	m.rec.write(rec)
	m.rec.mu.Lock()
	t := m.rec.spawns[rec.Cmd]
	if t == nil {
		t = &tally{}
		m.rec.spawns[rec.Cmd] = t
	}
	t.n++
	t.wall += end - m.start
	t.cpu += cpu
	m.rec.mu.Unlock()
}

func command(path string, args []string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".exe")
	if len(args) >= 3 && scriptFlag(args[1]) {
		for _, field := range strings.Fields(args[2]) {
			if n, _, ok := strings.Cut(field, "="); ok && isIdentifier(n) {
				continue
			}
			return name + " " + args[1] + " " + strings.TrimSuffix(filepath.Base(redactURL(field)), ".exe")
		}
		return name + " " + args[1]
	}
	return name
}

func summary(args []string) string {
	if len(args) < 2 {
		return ""
	}
	s := strings.Join(Redact(args)[1:], " ")
	if len(s) <= argsLimit {
		return s
	}
	cut := argsLimit
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "..."
}
