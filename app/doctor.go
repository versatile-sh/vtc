package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/trace"
)

const (
	lowDiskBytes  = 1 << 30
	lowMemoryByte = 2 << 30
)

// Probes are the machine readings shinsoku doctor takes; a nil field reads the real machine.
type Probes struct {
	GoVersion func(ctx context.Context) (string, error)
	GoEnv     func(ctx context.Context, key string) (string, error)
	ReadFile  func(path string) ([]byte, error)
	FreeBytes func(dir string) (uint64, bool)
}

var doctorCommand = command{
	name:    "doctor",
	summary: "Check the environment: Go, GOFLAGS, caches, TMPDIR, cgroup limits and CPUs, with a fix for each problem.",
	about:   "Each check is ok, warn or fail, and every warn or fail prints a fix line. The exit status is 1 when a check fails; a warning\nonly informs.",
	example: "shinsoku doctor",
	options: []option{jsonOption, cwdOption},
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

func (env Env) probes() Probes {
	p := Probes{}
	if env.Probes != nil {
		p = *env.Probes
	}
	if p.GoVersion == nil {
		p.GoVersion = func(ctx context.Context) (string, error) {
			cmd := exec.CommandContext(ctx, "go", "version")
			cmd.Dir, cmd.Env = env.Dir, env.Environ
			out, err := trace.Output(ctx, cmd)
			return strings.TrimSpace(string(out)), err
		}
	}
	if p.GoEnv == nil {
		p.GoEnv = func(ctx context.Context, key string) (string, error) {
			cmd := exec.CommandContext(ctx, "go", "env", "-json")
			cmd.Dir, cmd.Env = env.Dir, env.Environ
			out, err := trace.Output(ctx, cmd)
			if err != nil {
				return "", err
			}
			var all map[string]string
			if err := json.Unmarshal(out, &all); err != nil {
				return "", err
			}
			return all[key], nil
		}
	}
	if p.ReadFile == nil {
		p.ReadFile = os.ReadFile
	}
	if p.FreeBytes == nil {
		p.FreeBytes = freeBytes
	}
	return p
}

func doctorCmd(ctx context.Context, env Env, args []string, stdout io.Writer) error {
	c := doctorCommand
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("doctor takes no arguments (see shinsoku help doctor)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	checks := env.doctor(ctx)
	failed := false
	for _, ch := range checks {
		failed = failed || ch.Status == "fail"
	}
	if *asJSON {
		if err := printJSON(stdout, map[string]any{"ok": !failed, "checks": checks}); err != nil {
			return err
		}
	} else {
		renderDoctor(stdout, term.PaletteFor(stdout, env.Environ), checks)
	}
	if failed {
		return errFailed
	}
	return nil
}

func (env Env) doctor(ctx context.Context) []doctorCheck {
	p := env.probes()
	var out []doctorCheck
	add := func(name, status, detail, fix string) {
		out = append(out, doctorCheck{Name: name, Status: status, Detail: detail, Fix: fix})
	}
	if v, err := p.GoVersion(ctx); err != nil {
		add("go", "fail", "go is not on PATH", "install Go, or run the command through mise exec")
	} else {
		add("go", "ok", strings.TrimPrefix(v, "go version "), "")
	}
	env.checkGoFlags(ctx, p, add)
	env.checkGoCache(ctx, p, add)
	env.checkTemp(p, add)
	env.checkState(add)
	checkCgroup(p, env.CPUs, add)
	add("cpus", "ok", fmt.Sprintf("%d CPUs, default concurrency %s", env.CPUs, defaultConcurrency(env.CPUs)), "")
	env.checkProject(ctx, add)
	return out
}

func (env Env) checkGoFlags(ctx context.Context, p Probes, add func(name, status, detail, fix string)) {
	flags, err := p.GoEnv(ctx, "GOFLAGS")
	switch {
	case err != nil:
		add("GOFLAGS", "warn", "cannot read go env GOFLAGS", "run go env GOFLAGS to see why")
	case flags == "":
		add("GOFLAGS", "ok", "none", "")
	default:
		add("GOFLAGS", "warn", flags, "GOFLAGS changes every go command and is part of the plan identity: set it the same on every machine, or unset it")
	}
}

func (env Env) checkGoCache(ctx context.Context, p Probes, add func(name, status, detail, fix string)) {
	dir, err := p.GoEnv(ctx, "GOCACHE")
	switch {
	case err != nil || dir == "":
		add("GOCACHE", "warn", "cannot read go env GOCACHE", "run go env GOCACHE to see why")
	case dir == "off":
		add("GOCACHE", "warn", "off", "unset GOCACHE=off: every test binary is built again and kept binaries are never reused")
	case !writable(dir):
		add("GOCACHE", "fail", dir+" is not writable", "make "+dir+" writable, or point GOCACHE at a folder you own")
	default:
		add("GOCACHE", "ok", dir+" writable", "")
	}
}

func (env Env) checkTemp(p Probes, add func(name, status, detail, fix string)) {
	dir := env.temp()
	switch {
	case !filepath.IsAbs(dir):
		add("TMPDIR", "fail", dir+" is not an absolute path", "set TMPDIR to an absolute folder: steps change directory and would lose a relative one")
	case !writable(dir):
		add("TMPDIR", "fail", dir+" is not writable", "make "+dir+" writable, or set TMPDIR to a folder you own")
	default:
		detail := dir + " writable"
		if free, ok := p.FreeBytes(dir); ok {
			detail += ", " + gib(free) + " free"
			if free < lowDiskBytes {
				add("TMPDIR", "warn", detail, "free space under "+dir+": a run keeps a TMPDIR per step and the test binaries")
				return
			}
		}
		add("TMPDIR", "ok", detail, "")
	}
}

func (env Env) checkState(add func(name, status, detail, fix string)) {
	dir := filepath.Join(env.Dir, stateDir)
	if !writable(dir) {
		add("state", "fail", dir+" is not writable", "make "+dir+" writable: runs, times and the last pass are kept there")
		return
	}
	add("state", "ok", stateDir+"/ writable", "")
}

func checkCgroup(p Probes, cpus int, add func(name, status, detail, fix string)) {
	quota, period := cgroupCPU(p)
	memory := cgroupMemory(p)
	if quota <= 0 && memory <= 0 {
		add("cgroup", "ok", "no CPU or memory limit", "")
		return
	}
	detail, status, fix := []string{}, "ok", ""
	if quota > 0 {
		cores := float64(quota) / float64(period)
		detail = append(detail, fmt.Sprintf("CPU %.1f cores", cores))
		if cores < float64(cpus) {
			status, fix = "warn", fmt.Sprintf("the quota lets %.1f of %d CPUs run: pass --concurrency %d, or --cpus %.1f, so steps do not queue on throttled cores", cores, cpus, max(1, int(cores)), cores)
		}
	}
	if memory > 0 {
		detail = append(detail, "memory "+gib(uint64(memory)))
		if memory < lowMemoryByte {
			status = "warn"
			fix = strings.TrimSpace(fix + " a memory limit under 2 GiB can kill a parallel go test: lower --concurrency or set --mem")
		}
	}
	add("cgroup", status, strings.Join(detail, ", "), fix)
}

func (env Env) checkProject(ctx context.Context, add func(name, status, detail, fix string)) {
	if cfg, err := loadConfig(env); err != nil {
		add("config", "fail", err.Error(), "run shinsoku init in the project root")
	} else {
		add("config", "ok", fmt.Sprintf("%s, %s", plural(len(cfg.Gates), "gate"), plural(stepCount(cfg), "step")), "")
	}
	if env.Registry.Repo != nil && env.Registry.Repo.IsRepo(ctx, env.Dir) {
		add("git", "ok", "inside a repository", "")
		return
	}
	add("git", "warn", "not inside a git repository", "run git init: runs are keyed by commit and tree, and --affected needs a base")
}

func writable(dir string) bool {
	for {
		info, err := os.Stat(dir)
		if err == nil {
			return info.IsDir() && canWrite(dir)
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			return false
		}
		dir = parent
	}
}

func cgroupCPU(p Probes) (quota, period int64) {
	data, err := p.ReadFile("/sys/fs/cgroup/cpu.max")
	if err != nil {
		return 0, 1
	}
	f := strings.Fields(string(data))
	if len(f) != 2 || f[0] == "max" {
		return 0, 1
	}
	q, qerr := strconv.ParseInt(f[0], 10, 64)
	per, perr := strconv.ParseInt(f[1], 10, 64)
	if qerr != nil || perr != nil || per <= 0 {
		return 0, 1
	}
	return q, per
}

func cgroupMemory(p Probes) int64 {
	data, err := p.ReadFile("/sys/fs/cgroup/memory.max")
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func gib(b uint64) string {
	if b < 1<<30 {
		return fmt.Sprintf("%d MB", b>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
}

func renderDoctor(w io.Writer, p term.Palette, checks []doctorCheck) {
	rows := make([][]string, len(checks))
	for i, c := range checks {
		rows[i] = []string{c.Name, c.Status, c.Detail}
	}
	term.Table(w, p, []term.Col{{Head: "CHECK"}, {Head: "STATUS"}, {Head: "DETAIL"}}, rows, func(row, col int, cell string) string {
		if col != 1 {
			return cell
		}
		switch checks[row].Status {
		case "ok":
			return p.Green(cell)
		case "fail":
			return p.Red(cell)
		}
		return p.Yellow(cell)
	})
	for _, c := range checks {
		if c.Fix != "" {
			fmt.Fprintf(w, "fix %s: %s\n", c.Name, c.Fix)
		}
	}
}

func stepCount(cfg port.Config) int {
	n := 0
	for _, g := range cfg.Gates {
		n += len(g.Steps)
	}
	return n
}
