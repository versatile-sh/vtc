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

	"github.com/versatile-sh/shinsoku/port"
)

var perRunGoEnv = map[string]string{
	"GOGCCFLAGS": "embeds a temporary build directory the go command makes anew on every call",
	"GOCACHE":    "the build cache directory: its content is addressed by the inputs of each build, so its path changes no result",
	"GOMODCACHE": "the module cache directory: every module in it is checked against go.sum, so its path changes no result",
	"GOTMPDIR":   "the directory of the go command's temporary files, which may differ from one run to the next",
}

func inputsHash(ctx context.Context, env Env, g port.Gate) string {
	sum := sha256.New()
	version := exec.CommandContext(ctx, "go", "version")
	version.Dir, version.Env = env.Dir, env.Environ
	out, err := version.Output()
	if err != nil {
		out = []byte("unavailable\n")
	}
	fmt.Fprintf(sum, "go version\n%s", out)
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

func goEnv(ctx context.Context, env Env, extra map[string]string, sum hash.Hash) {
	cmd := exec.CommandContext(ctx, "go", "env", "-json")
	cmd.Dir, cmd.Env = env.Dir, slices.Clone(env.Environ)
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		cmd.Env = append(cmd.Env, k+"="+extra[k])
	}
	out, err := cmd.Output()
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
