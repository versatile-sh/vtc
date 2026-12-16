// Package runrec builds and keeps the run record: one versioned JSON document per test run or CI shard, holding
// what a dashboard reads (outcomes, times, CPU, memory, cache, flaky labels, hints) and never a command or an env value.
package runrec

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/insight"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

// Name, Version and Schema identify the document; File is its name inside a run folder.
const (
	Name    = "vtc.run"
	Version = 1
	Schema  = "vtc.run/1"
	File    = "run.json"

	legacySchema = "shinsoku.run/1"
)

// DefaultKeep is how many run records a project keeps when no cap is set.
const DefaultKeep = 200

// The kinds of run a record describes.
const (
	KindRun   = "run"
	KindShard = "shard"
)

const goSplitter = "gotest"

// Record is vtc.run/1: one run or CI shard, its steps, units, cache, flaky signal and hints.
type Record struct {
	Schema       string          `json:"schema"`
	ID           string          `json:"id"`
	Kind         string          `json:"kind"`
	Tool         string          `json:"tool"`
	Version      string          `json:"version"`
	Gate         string          `json:"gate,omitempty"`
	Task         string          `json:"task,omitempty"`
	Shard        *ShardOf        `json:"shard,omitempty"`
	Git          Git             `json:"git"`
	Mode         string          `json:"mode,omitempty"`
	OS           string          `json:"os"`
	Arch         string          `json:"arch"`
	HostCPUs     int             `json:"host_cpus"`
	Start        time.Time       `json:"start"`
	End          time.Time       `json:"end"`
	WallMS       int64           `json:"wall_ms"`
	CPUMS        int64           `json:"cpu_ms"`
	PeakRSSKiB   int64           `json:"peak_rss_kib"`
	Status       string          `json:"status"`
	Order        string          `json:"order,omitempty"`
	FirstFailure *schema.Failure `json:"first_failure,omitempty"`
	Steps        []Step          `json:"steps"`
	Packages     []Unit          `json:"packages"`
	Tests        []Unit          `json:"tests"`
	Cache        Cache           `json:"cache"`
	Flaky        []Flaky         `json:"flaky"`
	Hints        []Hint          `json:"hints"`
}

// ShardOf places a CI shard in its plan: its index from 0 and the shard count.
type ShardOf struct {
	Index int `json:"index"`
	Of    int `json:"of"`
}

// Git is the revision a run saw: the commit (short for a local run, full for a CI shard), branch, tree hash and dirty mark.
type Git struct {
	Commit string `json:"commit"`
	Branch string `json:"branch,omitempty"`
	Tree   string `json:"tree,omitempty"`
	Dirty  bool   `json:"dirty"`
}

// Step is one step or shard: how it ended and what the kernel accounted for it.
type Step struct {
	ID            string `json:"id"`
	SplitOf       string `json:"split_of,omitempty"`
	Status        string `json:"status"`
	ExitCode      int    `json:"exit_code"`
	StartOffsetMS int64  `json:"start_offset_ms"`
	WallMS        int64  `json:"wall_ms"`
	CPUMS         int64  `json:"cpu_ms"`
	PeakRSSKiB    int64  `json:"peak_rss_kib"`
	EstimateMS    int64  `json:"estimate_ms,omitempty"`
	ReusedFrom    string `json:"reused_from,omitempty"`
	Way           *Way   `json:"way,omitempty"`
}

// Way is the processes of each package the engine cut by test on one machine, and how long the tests were expected to take without and with
// the cut, and took.
type Way struct {
	Cut        map[string]int `json:"cut"`
	PlainMS    int64          `json:"plain_ms"`
	ExpectedMS int64          `json:"expected_ms"`
	TookMS     int64          `json:"took_ms"`
}

func wayOf(w *port.Way) *Way {
	if w == nil {
		return nil
	}
	out := &Way{Cut: map[string]int{}, PlainMS: w.Plain.Milliseconds(), ExpectedMS: w.Expected.Milliseconds(), TookMS: w.Took.Milliseconds()}
	for _, c := range w.Cut {
		out.Cut[c.Name] = c.Processes
	}
	return out
}

// Unit is one package or top-level test: its outcome, time, whether the test cache replayed it and the estimated time that saved.
type Unit struct {
	Name    string `json:"name"`
	Package string `json:"package,omitempty"`
	Step    string `json:"step"`
	Outcome string `json:"outcome"`
	MS      int64  `json:"ms"`
	Cached  bool   `json:"cached,omitempty"`
	SavedMS int64  `json:"saved_ms_est,omitempty"`
	Retries int    `json:"retries,omitempty"`
	Flaky   string `json:"flaky,omitempty"`
}

// Cache counts the packages the go test cache replayed; SavedMS estimates the time saved from their times recorded before this run.
type Cache struct {
	Units      int     `json:"units"`
	Hits       int     `json:"hits"`
	Misses     int     `json:"misses"`
	HitRate    float64 `json:"hit_rate"`
	SavedMS    int64   `json:"saved_ms_est"`
	Unaffected int     `json:"unaffected_steps"`
}

// Flaky is one failed test a shard reran alone: its label, and the reruns that passed and failed.
type Flaky struct {
	Name    string `json:"name"`
	Package string `json:"package"`
	Label   string `json:"label"`
	Passed  int    `json:"passed"`
	Failed  int    `json:"failed"`
}

// Hint is one bottleneck the detectors found in the run's own results, without history.
type Hint struct {
	Kind     string `json:"kind"`
	Subject  string `json:"subject"`
	ImpactMS int64  `json:"impact_ms"`
	Detail   string `json:"detail"`
}

// Input is what Build reads: the run as report.json holds it, the unit results by step id, the times recorded
// before the run by split step id, and the flaky recheck of a shard.
type Input struct {
	ID      string
	Kind    string
	Task    string
	Shard   *ShardOf
	Report  schema.Report
	Results map[string]port.ShardResults
	Before  map[string]map[string]time.Duration
	Branch  string
	Commit  string
	Flaky   *flaky.Report
	OS      string
	Arch    string
}

// Build turns a finished run into its record; it copies no command, reason, log path or environment value.
func Build(in Input) Record {
	rep := in.Report
	r := Record{
		Schema: Schema, ID: in.ID, Kind: in.Kind, Tool: rep.Tool, Version: rep.Version, Gate: rep.Gate, Task: in.Task, Shard: in.Shard,
		OS: in.OS, Arch: in.Arch, Mode: string(rep.Mode), HostCPUs: rep.HostCPUs, Start: rep.Start.UTC(), WallMS: rep.WallMS, Status: string(rep.Status), Order: rep.Order, FirstFailure: rep.FirstFailure,
		Steps: []Step{}, Packages: []Unit{}, Tests: []Unit{}, Flaky: []Flaky{}, Hints: []Hint{},
	}
	r.End = r.Start.Add(time.Duration(rep.WallMS) * time.Millisecond)
	r.Git.Commit, r.Git.Branch = in.Commit, in.Branch
	if rep.Git != nil {
		r.Git.Commit, r.Git.Tree, r.Git.Dirty = cmp.Or(in.Commit, rep.Git.Head), rep.Git.Tree, rep.Git.Dirty
	}
	for _, s := range rep.Steps {
		if s.Status == schema.StatusUnaffected {
			r.Cache.Unaffected++
		}
		cpu := s.UserCPUMS + s.SystemCPUMS
		r.CPUMS += cpu
		r.PeakRSSKiB = max(r.PeakRSSKiB, s.PeakRSSKiB)
		r.Steps = append(r.Steps, Step{ID: s.ID, SplitOf: s.SplitOf, Status: string(s.Status), ExitCode: s.ExitCode, StartOffsetMS: s.StartOffsetMS,
			WallMS: s.WallMS, CPUMS: cpu, PeakRSSKiB: s.PeakRSSKiB, EstimateMS: s.EstimateMS, ReusedFrom: s.ReusedFrom, Way: wayOf(in.Results[s.ID].Way)})
		got, ok := in.Results[s.ID]
		if !ok {
			continue
		}
		r.units(s, got, in.Before[cmp.Or(s.SplitOf, s.ID)])
	}
	r.flaky(in.Flaky)
	r.passedAgain(in.Results)
	if r.Cache.Units > 0 {
		r.Cache.HitRate = math.Round(float64(r.Cache.Hits)/float64(r.Cache.Units)*1000) / 1000
	}
	r.Cache.Misses = r.Cache.Units - r.Cache.Hits
	byTime := func(a, b Unit) int { return cmp.Or(cmp.Compare(b.MS, a.MS), strings.Compare(a.Name, b.Name)) }
	slices.SortStableFunc(r.Packages, byTime)
	slices.SortStableFunc(r.Tests, byTime)
	analysed := insight.Analyze(insight.Run{Report: rep, Results: in.Results}, nil, nil, insight.Options{Top: 1})
	for _, f := range analysed.Findings {
		r.Hints = append(r.Hints, Hint{Kind: f.Kind, Subject: f.Subject, ImpactMS: f.ImpactMS, Detail: f.Detail})
	}
	return r
}

func (r *Record) units(s schema.StepRun, got port.ShardResults, before map[string]time.Duration) {
	cached := map[string]bool{}
	for _, p := range got.Packages {
		u := Unit{Name: p.Name, Package: p.Package, Step: s.ID, Outcome: p.Result, MS: got.Times[p.Name].Milliseconds(), Cached: p.Cached}
		r.Cache.Units++
		if p.Cached {
			cached[p.Name] = true
			r.Cache.Hits++
			u.SavedMS = before[p.Name].Milliseconds()
			r.Cache.SavedMS += u.SavedMS
		}
		r.Packages = append(r.Packages, u)
	}
	for _, t := range got.Tests {
		key, top := t.Name, true
		if s.Splitter == goSplitter && t.Package != "" {
			test, _ := strings.CutPrefix(t.Name, t.Package+".")
			key, top = t.Package+" "+test, !strings.Contains(test, "/")
		}
		if !top {
			continue
		}
		u := Unit{Name: t.Name, Package: t.Package, Step: s.ID, Outcome: t.Result, MS: got.Times[key].Milliseconds(), Cached: t.Cached || cached[t.Package]}
		if u.Cached {
			u.SavedMS = before[key].Milliseconds()
		}
		r.Tests = append(r.Tests, u)
	}
}

func (r *Record) flaky(rep *flaky.Report) {
	if rep == nil {
		return
	}
	at := map[string]int{}
	for i, t := range r.Tests {
		at[t.Name] = i
	}
	for _, it := range rep.Tests {
		if it.Name == "" {
			continue
		}
		name := it.Package + "." + it.Name
		r.Flaky = append(r.Flaky, Flaky{Name: name, Package: it.Package, Label: it.Label, Passed: it.Passed, Failed: it.Failed})
		if i, ok := at[name]; ok {
			r.Tests[i].Retries, r.Tests[i].Flaky = it.Runs, it.Label
		}
	}
}

func (r *Record) passedAgain(results map[string]port.ShardResults) {
	for _, id := range slices.Sorted(maps.Keys(results)) {
		for _, f := range results[id].Flaky {
			r.Flaky = append(r.Flaky, Flaky{Name: f.Name, Package: f.Package, Label: flaky.LabelFlaky, Passed: 1})
			if i := slices.IndexFunc(r.Tests, func(t Unit) bool { return t.Name == f.Name }); i >= 0 {
				r.Tests[i].Retries, r.Tests[i].Flaky = 1, flaky.LabelFlaky
			}
		}
	}
}

// Write saves rec as <root>/<rec.ID>/run.json through a temporary file and a rename, then keeps the newest keep
// records; a failed prune is ignored, and pruning never removes anything but run records and the folders they emptied.
func Write(root string, rec Record, keep int) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rec); err != nil {
		return "", fmt.Errorf("encode run record: %w", err)
	}
	dir := filepath.Join(root, rec.ID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("write run record: %w", err)
	}
	path := filepath.Join(dir, File)
	tmp := path + ".tmp"
	err := os.WriteFile(tmp, buf.Bytes(), 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("write run record: %w", err)
	}
	Prune(root, keep)
	return path, nil
}

// Prune removes the run records of root beyond the newest keep, by folder name (they start with the UTC start time), with any
// temporary copy left beside them and each folder left empty; it removes no report.json, log or other file, and ignores errors.
func Prune(root string, keep int) {
	names := List(root)
	if keep < 1 || len(names) <= keep {
		return
	}
	for _, name := range names[:len(names)-keep] {
		dir := filepath.Join(root, name)
		_ = os.Remove(filepath.Join(dir, File+".tmp"))
		if os.Remove(filepath.Join(dir, File)) == nil {
			_ = os.Remove(dir)
		}
	}
}

// List returns the run names under root whose folder holds a run record, oldest first.
func List(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || !ValidName(e.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, e.Name(), File)); err == nil {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

var namePattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[a-z0-9][a-z0-9-]*$`)

// ValidName reports whether name has the shape of a run folder vtc writes, a UTC time and lowercase words: never a path.
func ValidName(name string) bool {
	return namePattern.MatchString(name)
}

// ErrNotFound is returned by Load when no record has the name asked for.
var ErrNotFound = errors.New("no run record")

// Outcome is a record as far as the failure order needs it: Failed is false when no step, package or test of it failed, and
// then only its schema, gate and kind were read.
type Outcome struct {
	Record
	Failed bool
}

var failedWords = [][]byte{[]byte(`"fail"`), []byte(`"` + schema.StatusFailed + `"`), []byte(`"` + schema.StatusTimedOut + `"`)}

// LoadOutcome reads the record of the run name under root, in full only when the text of the file holds the word of a failure.
func LoadOutcome(root, name string) (Outcome, error) {
	data, err := read(root, name)
	if err != nil {
		return Outcome{}, err
	}
	if slices.ContainsFunc(failedWords, func(w []byte) bool { return bytes.Contains(data, w) }) || !bytes.HasSuffix(data, []byte("}\n")) {
		r, err := decode(name, data)
		return Outcome{Record: r, Failed: true}, err
	}
	var head struct {
		Schema, Kind, Gate string
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return Outcome{}, fmt.Errorf("read run record %s: %w", name, err)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return Outcome{}, fmt.Errorf("read run record %s: %w", name, err)
		}
		switch key {
		case "schema":
			err = dec.Decode(&head.Schema)
		case "kind":
			err = dec.Decode(&head.Kind)
		case "gate":
			err = dec.Decode(&head.Gate)
		case "steps":
			return Outcome{Record: Record{Schema: head.Schema, Kind: head.Kind, Gate: head.Gate}}, known(name, &head.Schema)
		default:
			var skipped json.RawMessage
			err = dec.Decode(&skipped)
		}
		if err != nil {
			return Outcome{}, fmt.Errorf("read run record %s: %w", name, err)
		}
	}
	return Outcome{}, fmt.Errorf("read run record %s: it names no steps", name)
}

func known(name string, version *string) error {
	if *version == legacySchema {
		*version = Schema
	}
	if *version != Schema {
		return fmt.Errorf("run record %s has schema %q, want %s", name, *version, Schema)
	}
	return nil
}

// Load reads the record of the run name under root, refusing any name that is not a run name.
func Load(root, name string) (Record, error) {
	data, err := read(root, name)
	if err != nil {
		return Record{}, err
	}
	return decode(name, data)
}

func read(root, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("%w: %q is not a run name", ErrNotFound, name)
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(root, name, File)))
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, fmt.Errorf("%w %q in %s", ErrNotFound, name, root)
	}
	return data, err
}

func decode(name string, data []byte) (Record, error) {
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, fmt.Errorf("read run record %s: %w", name, err)
	}
	if err := known(name, &r.Schema); err != nil {
		return Record{}, err
	}
	return r, nil
}
