package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/fingerprint"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/split/gotest/gocache"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/tmpslot"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const (
	replaySuffix  = ".replay.json"
	replaySettled = 2 * time.Second
	resultsVar    = "VTC_RESULTS"
	debugVar      = "VTC_DEBUG"
)

type replayCapture struct {
	Units []string       `json:"units"`
	Calls []capturedCall `json:"calls"`
}

type capturedCall struct {
	Words []string `json:"words"`
	Graph string   `json:"graph"`
	Tmp   string   `json:"tmp"`
	Dir   string   `json:"dir"`
}

func (r *stepRunner) captureReplay(step port.Step, units []string, shards []port.Step) {
	root, err := tmpslot.Root(r.env.temp())
	if err != nil {
		return
	}
	capture := replayCapture{Units: units}
	runs := make([][]string, len(shards))
	for i, sh := range shards {
		tmp := filepath.Join(r.slotBase(root, sh), "0")
		for j, command := range sh.Run {
			calls, ok := gotest.Calls(command, resultsRedirect)
			if !ok {
				return
			}
			graphs := make([]string, len(calls))
			for n := range calls {
				if _, err := gocache.ParseCall(calls[n], nil); err != nil {
					return
				}
				graphs[n] = filepath.Join(r.dir.Path, "steps", fmt.Sprintf("%s.%d.%d.graph.json", sh.ID, j, n))
				capture.Calls = append(capture.Calls, capturedCall{Words: calls[n], Graph: graphs[n], Tmp: tmp, Dir: filepath.Join(r.env.Dir, sh.Dir)})
			}
			with, ok := gotest.WithFlag(command, resultsRedirect, func(n int) string { return "-" + gocache.GraphFlag + "=" + graphs[n] })
			if !ok {
				return
			}
			runs[i] = append(runs[i], with)
		}
	}
	data, err := json.Marshal(capture)
	if err != nil {
		return
	}
	file := filepath.Join(r.dir.Path, "steps", step.ID+replaySuffix)
	if os.MkdirAll(filepath.Dir(file), 0o750) != nil || os.WriteFile(file, data, 0o600) != nil {
		return
	}
	for i := range shards {
		shards[i].Run = runs[i]
	}
}

func dropCapture(runDir, id string) {
	file := filepath.Join(runDir, "steps", id+replaySuffix)
	if data, err := os.ReadFile(filepath.Clean(file)); err == nil {
		var c replayCapture
		if json.Unmarshal(data, &c) == nil {
			for _, call := range c.Calls {
				_ = os.Remove(call.Graph)
			}
		}
	}
	_ = os.Remove(file)
}

type replayEnv struct {
	version, cache, goroot, tooldir, cgo, cc, cxx string
	goflags                                       []string
}

func goEnvForReplay(ctx context.Context, env Env, s port.Step) (replayEnv, string) {
	out, err := goEnvOutput(ctx, env, s.Env)
	var vars map[string]string
	if err == nil {
		err = json.Unmarshal(out, &vars)
	}
	if err != nil {
		return replayEnv{}, "go env cannot be read"
	}
	switch {
	case vars["GOCACHEPROG"] != "":
		return replayEnv{}, "GOCACHEPROG keeps go's cache outside its directory"
	case vars["GOOS"] != vars["GOHOSTOS"] || vars["GOARCH"] != vars["GOHOSTARCH"]:
		return replayEnv{}, "the tests are built for another system"
	case strings.ContainsAny(vars["GOFLAGS"], `'"`):
		return replayEnv{}, "GOFLAGS is quoted"
	}
	return replayEnv{
		version: vars["GOVERSION"], cache: vars["GOCACHE"], goroot: vars["GOROOT"], tooldir: vars["GOTOOLDIR"], cgo: vars["CGO_ENABLED"],
		cc: vars["CC"], cxx: vars["CXX"], goflags: strings.Fields(vars["GOFLAGS"]),
	}, ""
}

func proveReplay(ctx context.Context, env Env, lp *lastPass, s port.Step, runDir string) *schema.Replay {
	data, err := os.ReadFile(filepath.Clean(filepath.Join(runDir, "steps", s.ID+replaySuffix)))
	var c replayCapture
	if err != nil || json.Unmarshal(data, &c) != nil || len(c.Calls) == 0 {
		return nil
	}
	ge, why := goEnvForReplay(ctx, env, s)
	if why != "" {
		return nil
	}
	out := &schema.Replay{GoVersion: ge.version, GoCache: ge.cache, GoFlags: ge.goflags, Stamps: map[string]string{}}
	ran := map[string]bool{}
	var build []string
	for i, call := range c.Calls {
		parsed, err := gocache.ParseCall(call.Words, ge.goflags)
		if err != nil || len(parsed.Packages) == 0 || (i > 0 && !slices.Equal(parsed.Build, build)) {
			return nil
		}
		build = parsed.Build
		links, err := readLinks(call.Graph)
		if err != nil {
			return nil
		}
		rc := schema.ReplayCall{Args: parsed.TestArgs, Tmp: call.Tmp, Dir: call.Dir}
		for _, p := range slices.Sorted(maps.Keys(links)) {
			rc.Packages = append(rc.Packages, schema.ReplayPackage{Path: p, LinkID: links[p]})
			ran[p] = true
		}
		out.Calls = append(out.Calls, rc)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(ran)), slices.Sorted(slices.Values(c.Units))) {
		return nil
	}
	listed, ok := listReplay(ctx, env, s, build, slices.Sorted(maps.Keys(ran)))
	if !ok {
		return nil
	}
	for i := range out.Calls {
		for j := range out.Calls[i].Packages {
			p := &out.Calls[i].Packages[j]
			l, found := listed[p.Path]
			if !found || l.Tests != (p.LinkID != "") || l.Tree == "" {
				return nil
			}
			p.Dir, p.Root = l.Dir, l.Tree
		}
	}
	inputs, ok := replayInputs(env, ge, listed)
	if !ok {
		return nil
	}
	covered := coveredBy(lp.files)
	settled := lp.start.Add(-replaySettled)
	for _, file := range inputs {
		if covered(env.Dir, file) {
			continue
		}
		stamp, changed, ok := gocache.Stamp(file)
		if !ok || !changed.Before(settled) {
			return nil
		}
		out.Stamps[file] = stamp
	}
	if replayFails(ctx, env, s, out) != "" {
		return nil
	}
	return out
}

func hidesReads(env Env, s port.Step) bool {
	words := strings.Fields(strings.Join(s.Run, " "))
	for _, kv := range slices.Concat(env.Environ, mapPairs(s.Env)) {
		if v, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			words = slices.Concat(strings.Fields(v), words)
		}
	}
	for i, w := range words {
		w = strings.TrimLeft(w, "-")
		if w == "count=1" || w == "test.count=1" || ((w == "count" || w == "test.count") && i+1 < len(words) && words[i+1] == "1") {
			return true
		}
	}
	return false
}

func mapPairs(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

func proveReads(ctx context.Context, env Env, s port.Step, runDir string) (map[string]map[string]string, bool) {
	if hidesReads(env, s) {
		return nil, true
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(runDir, "steps", s.ID+replaySuffix)))
	var c replayCapture
	if err != nil || json.Unmarshal(data, &c) != nil || len(c.Calls) == 0 {
		return nil, false
	}
	ge, why := goEnvForReplay(ctx, env, s)
	if why != "" {
		return nil, false
	}
	cache, err := gocache.Open(ge.cache, ge.version)
	if err != nil {
		return nil, false
	}
	lookup := testEnv(env, s)
	out, blind := map[string]map[string]string{}, false
	for _, call := range c.Calls {
		parsed, err := gocache.ParseCall(call.Words, ge.goflags)
		if err != nil {
			return nil, false
		}
		links, err := readLinks(call.Graph)
		if err != nil {
			return nil, false
		}
		for p, link := range links {
			if link == "" {
				continue
			}
			names, err := cache.Reads(gocache.Package{LinkID: link}, parsed.TestArgs)
			if errors.Is(err, gocache.ErrUncacheable) {
				blind = true
				continue
			}
			if err != nil {
				return nil, false
			}
			if out[p] == nil {
				out[p] = map[string]string{}
			}
			for _, name := range names {
				if !runnerSets(name) {
					out[p][name] = envDigest(lookup, name)
				}
			}
		}
	}
	return out, blind
}

func inheritedSum(env Env, g port.Gate, s port.Step) string {
	sum := sha256.New()
	for _, kv := range fingerprint.Inherited(env.Environ, s.Env, g.IgnoreEnv) {
		fmt.Fprintf(sum, "env %q\n", kv)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

func readsChanged(env Env, g port.Gate, s port.Step, rec schema.Pass) string {
	reads := rec.Reads
	switch {
	case rec.Blind && rec.Env != inheritedSum(env, g, s):
		return "an argument of " + s.ID + " hides what its tests read, and the environment changed since its last pass, so go test decides what runs again"
	case !rec.Blind && len(reads) == 0:
		return "the last pass did not record the variables its tests read"
	}
	lookup := testEnv(env, s)
	for _, p := range slices.Sorted(maps.Keys(reads)) {
		for _, name := range slices.Sorted(maps.Keys(reads[p])) {
			if reads[p][name] != envDigest(lookup, name) {
				return p + " reads " + name + ", which changed since the last pass of " + s.ID + ", so go test decides what runs again"
			}
		}
	}
	return ""
}

func runnerSets(name string) bool { return name == "TMPDIR" || name == "PWD" }

func testEnv(env Env, s port.Step) func(string) (string, bool) {
	vars := map[string]string{}
	for _, kv := range env.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			vars[k] = v
		}
	}
	maps.Copy(vars, s.Env)
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

func envDigest(lookup func(string) (string, bool), name string) string {
	v, ok := lookup(name)
	prefix := "unset:"
	if ok {
		prefix = "set:"
	}
	sum := sha256.Sum256([]byte(prefix + v))
	return hex.EncodeToString(sum[:])
}

func listReplay(ctx context.Context, env Env, s port.Step, build, pkgs []string) (map[string]gotest.Package, bool) {
	runner := gotestsplit.CLI{Environ: env.Environ}.WithEnv(s.Env)
	g, err := gotest.New(gotest.WithBuildFlags(runner, build))
	if err != nil {
		return nil, false
	}
	c, err := g.Closure(ctx, filepath.Join(env.Dir, s.Dir), pkgs)
	if err != nil {
		return nil, false
	}
	out := map[string]gotest.Package{}
	for _, p := range c.For(nil) {
		out[p.ImportPath] = p
	}
	return out, true
}

func replayInputs(env Env, ge replayEnv, listed map[string]gotest.Package) ([]string, bool) {
	files := map[string]bool{filepath.Join(ge.goroot, "bin", "go"): true}
	tools, err := os.ReadDir(ge.tooldir)
	if ge.goroot == "" || ge.tooldir == "" || err != nil {
		return nil, false
	}
	files[ge.tooldir] = true
	for _, t := range tools {
		files[filepath.Join(ge.tooldir, t.Name())] = true
	}
	need := map[string]bool{}
	for _, p := range listed {
		if p.TestMain {
			continue
		}
		for _, tool := range p.CgoTools {
			need[tool] = true
		}
		files[p.Dir] = true
		for _, f := range p.Files {
			full := filepath.Join(p.Dir, f)
			files[full], files[filepath.Dir(full)] = true, true
		}
		for m := p.Module; m != nil; m = m.Replace {
			if m.GoMod != "" {
				files[m.GoMod] = true
			}
			if m.Dir != "" {
				files[filepath.Join(m.Dir, "go.sum")] = true
			}
		}
	}
	if need["FC"] || need["swig"] || need["pkg-config"] {
		return nil, false
	}
	if ge.cgo == "1" {
		for tool, value := range map[string]string{"CC": ge.cc, "CXX": ge.cxx} {
			if !need[tool] {
				continue
			}
			exe, ok := lookTool(env, value)
			if !ok {
				return nil, false
			}
			files[exe] = true
		}
	}
	return slices.Sorted(maps.Keys(files)), true
}

func lookTool(env Env, value string) (string, bool) {
	fields := strings.Fields(value)
	if len(fields) == 0 || strings.ContainsAny(value, `'"`) {
		return "", false
	}
	name := fields[0]
	if strings.ContainsRune(name, filepath.Separator) {
		return name, filepath.IsAbs(name)
	}
	for _, dir := range filepath.SplitList(environValue(env.Environ, "PATH")) {
		full := filepath.Join(dir, name)
		if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return full, filepath.IsAbs(full)
		}
	}
	return "", false
}

func environValue(environ []string, name string) string {
	value := ""
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

func coveredBy(files map[string]string) func(root, file string) bool {
	dirs := map[string]bool{}
	for key := range files {
		for d := path.Dir(key); d != "." && d != "/" && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return func(root, file string) bool {
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return false
		}
		key := filepath.ToSlash(rel)
		if _, ok := files[key]; ok {
			return true
		}
		return dirs[key] || (key == "." && len(files) > 0)
	}
}

func replayFails(ctx context.Context, env Env, s port.Step, rp *schema.Replay) string {
	if !gocache.Supported {
		return "this system cannot stamp the build inputs"
	}
	if rp == nil {
		return "the last pass did not record what go test's cache keyed it on"
	}
	ge, why := goEnvForReplay(ctx, env, s)
	if why != "" {
		return why
	}
	if ge.version != rp.GoVersion || ge.cache != rp.GoCache {
		return "the go version or its build cache changed"
	}
	if !slices.Equal(ge.goflags, rp.GoFlags) {
		return "GOFLAGS changed"
	}
	cache, err := gocache.Open(ge.cache, ge.version)
	if err != nil {
		return err.Error()
	}
	for _, file := range slices.Sorted(maps.Keys(rp.Stamps)) {
		if got, _, ok := gocache.Stamp(file); !ok || got != rp.Stamps[file] {
			return "the build input " + file + " changed"
		}
	}
	now := time.Now()
	if env.Now != nil {
		now = env.Now()
	}
	for _, call := range rp.Calls {
		e := gocache.Env{Lookup: callEnv(env, s, call), Volatile: []string{resultsVar}}
		for _, p := range call.Packages {
			if p.LinkID == "" {
				continue
			}
			if err := cache.Replays(gocache.Package{Dir: p.Dir, Root: p.Root, LinkID: p.LinkID}, call.Args, e, now); err != nil {
				return p.Path + ": " + err.Error()
			}
		}
	}
	return ""
}

func callEnv(env Env, s port.Step, call schema.ReplayCall) func(string) (string, bool) {
	vars := map[string]string{}
	for _, kv := range env.Environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			vars[k] = v
		}
	}
	vars["TMPDIR"] = call.Tmp
	maps.Copy(vars, s.Env)
	vars["PWD"] = call.Dir
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

func readLinks(graph string) (map[string]string, error) {
	f, err := os.Open(filepath.Clean(graph))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return gocache.Links(f)
}
