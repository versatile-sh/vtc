package app

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest/impact"
	splitter "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
)

const learnLockTTL = 2 * time.Hour

func lockPath(dir, gate, step string) string {
	return impactPath(dir, gate, step) + ".lock"
}

func acquireLearnLock(path string) bool {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false
	}
	for range 2 {
		f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return true
		}
		info, serr := os.Stat(path)
		if serr != nil || time.Since(info.ModTime()) < learnLockTTL {
			return false
		}
		_ = os.Remove(path)
	}
	return false
}

func learnCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	if len(args) != 3 {
		return badUsage("learn-impact needs <dir> <gate> <step>")
	}
	env, err := env.at(args[0])
	if err != nil {
		return err
	}
	return learnImpact(ctx, env, args[1], args[2], stderr)
}

func learnImpact(ctx context.Context, env Env, gate, stepID string, warn io.Writer) error {
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, gate)
	if err != nil {
		return err
	}
	idx := slices.IndexFunc(g.Steps, func(s port.Step) bool { return s.ID == stepID && lastPassTask(s) })
	if idx < 0 {
		return nil
	}
	step := g.Steps[idx]
	rec, ok := env.passes().Load(g.Name, step.ID)
	if !ok {
		return nil
	}
	path := impactPath(env.Dir, g.Name, step.ID)
	lock := lockPath(env.Dir, g.Name, step.ID)
	if !acquireLearnLock(lock) {
		return nil
	}
	defer os.Remove(lock)
	if m, found, err := impact.Load(path); err == nil && found {
		if version, err := goVersion(ctx, env, step); err == nil && m.Valid(version, rec.Key) && maps.Equal(m.Files, rec.Files) {
			return nil
		}
	}
	snap, ok := env.Registry.Repo.(snapshotter)
	if !ok {
		return nil
	}
	if !sameFiles(ctx, snap, env.Dir, rec.Files) {
		return nil
	}
	lister, ok := env.lister(step)
	if !ok {
		return nil
	}
	pkgs, err := lister.Packages(ctx, step, env.Dir, nil)
	if err != nil {
		return err
	}
	flags, err := splitter.Flags(step)
	if err != nil {
		return err
	}
	m, err := impact.Learn(ctx, env.Registry.Commands, impact.LearnOptions{
		Root: env.Dir, Dir: filepath.Join(env.Dir, step.Dir), Packages: pkgs, Flags: gotest.CompileFlags(flags),
		TestFlags: gotest.BinaryFlags(flags), Env: stepEnv(step), Key: rec.Key, Files: rec.Files, Twice: true,
	})
	if err != nil {
		return err
	}
	if !sameFiles(ctx, snap, env.Dir, rec.Files) {
		fmt.Fprintln(warn, "shinsoku: the tree changed while learning the impact map; it was discarded")
		return nil
	}
	return m.Save(path)
}

func sameFiles(ctx context.Context, snap snapshotter, dir string, files map[string]string) bool {
	_, now, ok := snap.Snapshot(ctx, dir)
	return ok && maps.Equal(now, files)
}

func stepEnv(step port.Step) []string {
	out := make([]string, 0, len(step.Env))
	for _, k := range slices.Sorted(maps.Keys(step.Env)) {
		out = append(out, k+"="+step.Env[k])
	}
	return out
}

func spawnLearn(ctx context.Context, environ []string, dir, gate, step string) {
	exe := self()
	if exe == "" {
		return
	}
	attr := &os.ProcAttr{Dir: dir, Env: environ}
	detach(attr)
	argv := []string{exe, "learn-impact", dir, gate, step}
	m := trace.Begin(ctx)
	p, err := os.StartProcess(exe, argv, attr)
	m.Detached(argv, err)
	if err == nil {
		_ = p.Release()
	}
}
