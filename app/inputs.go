package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/trace"
)

var perRunGoEnv = map[string]string{
	"GOGCCFLAGS": "embeds a temporary build directory the go command makes anew on every call",
	"GOCACHE":    "the build cache directory: its content is addressed by the inputs of each build, so its path changes no result",
	"GOMODCACHE": "the module cache directory: every module in it is checked against go.sum, so its path changes no result",
	"GOTMPDIR":   "the directory of the go command's temporary files, which may differ from one run to the next",
}

func inputsHash(ctx context.Context, env Env, g port.Gate) string {
	sum := sha256.New()
	envs := []map[string]string{nil}
	for _, s := range g.Steps {
		if len(s.Env) > 0 && !slices.ContainsFunc(envs, func(e map[string]string) bool { return maps.Equal(e, s.Env) }) {
			envs = append(envs, s.Env)
		}
		for _, k := range slices.Sorted(maps.Keys(s.Env)) {
			fmt.Fprintf(sum, "env %q %q %q\n", s.ID, k, s.Env[k])
		}
	}
	for _, e := range envs {
		goEnv(ctx, env, e, sum)
	}
	return "sha256-" + hex.EncodeToString(sum.Sum(nil))
}

type goEnvMemoKey struct{}

type goEnvMemo struct {
	mu      sync.Mutex
	answers map[string]goEnvAnswer
}

type goEnvAnswer struct {
	out []byte
	err error
}

func withGoEnvMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, goEnvMemoKey{}, &goEnvMemo{answers: map[string]goEnvAnswer{}})
}

func goEnvOutput(ctx context.Context, env Env, extra map[string]string) ([]byte, error) {
	read := func() ([]byte, error) {
		ctx, sp := trace.Start(ctx, "goenv", "go env")
		defer sp.End()
		key, cacheable := goEnvKey(env, extra)
		if cacheable {
			if out, ok := readGoEnvCache(env, key); ok {
				sp.Str("cache", "hit")
				trace.File(ctx, "read", goEnvFile(env, key))
				return out, nil
			}
		}
		sp.Str("cache", "miss")
		cmd := exec.CommandContext(ctx, goFor(env, extra), "env", "-json")
		cmd.Dir, cmd.Env = env.Dir, slices.Clone(env.Environ)
		for _, k := range slices.Sorted(maps.Keys(extra)) {
			cmd.Env = append(cmd.Env, k+"="+extra[k])
		}
		out, err := trace.Output(ctx, cmd)
		if err == nil && cacheable {
			writeGoEnvCache(env, key, out)
			trace.File(ctx, "write", goEnvFile(env, key))
		}
		return out, err
	}
	m, _ := ctx.Value(goEnvMemoKey{}).(*goEnvMemo)
	if m == nil {
		return read()
	}
	key := env.Dir + "\x00" + strings.Join(env.Environ, "\x01")
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		key += "\x00" + k + "=" + extra[k]
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.answers[key]; ok {
		return a.out, a.err
	}
	out, err := read()
	m.answers[key] = goEnvAnswer{out, err}
	return out, err
}

func goEnv(ctx context.Context, env Env, extra map[string]string, sum hash.Hash) {
	out, err := goEnvOutput(ctx, env, extra)
	var vars map[string]string
	if err == nil {
		err = json.Unmarshal(out, &vars)
	}
	if err != nil {
		fmt.Fprintf(sum, "go env unavailable\n")
		return
	}
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if _, perRun := perRunGoEnv[k]; !perRun {
			fmt.Fprintf(sum, "go env %q %q\n", k, vars[k])
		}
	}
	if work := vars["GOWORK"]; work != "" && work != "off" {
		for _, path := range []string{work, filepath.Join(filepath.Dir(work), "go.work.sum")} {
			data, err := os.ReadFile(filepath.Clean(path))
			fmt.Fprintf(sum, "file %q %x %t\n", path, sha256.Sum256(data), err == nil)
		}
	}
	fmt.Fprintln(sum, "--")
}
