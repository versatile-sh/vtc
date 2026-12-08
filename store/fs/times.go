package fs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/versatile-sh/shinsoku/port"
)

// TimesSchema is the version of a times file.
const TimesSchema = 1

// ErrCorruptTimes is returned by Load when a times file cannot be read as one; callers plan as if none were recorded.
var ErrCorruptTimes = errors.New("corrupt times file")

// Times keeps the unit times of each split step in Root, normally .shinsoku/times, one <step id>.json per step.
type Times struct {
	Root string
}

type timesFile struct {
	Schema     int              `json:"schema"`
	Step       string           `json:"step"`
	Splitter   string           `json:"splitter"`
	UnitsMS    map[string]int64 `json:"units_ms"`
	OverheadMS []int64          `json:"overhead_ms,omitempty"`
	Layout     [][]string       `json:"layout,omitempty"`
	Replay     *replayRecord    `json:"replay,omitempty"`
}

type replayRecord struct {
	Definition string   `json:"definition"`
	Tree       string   `json:"tree"`
	Units      []string `json:"units"`
	All        bool     `json:"all,omitempty"`
}

// KeepOverhead is how many of the latest per-package overhead samples a times file keeps.
const KeepOverhead = 20

// Load returns the recorded unit times of step, or none when nothing was recorded for its splitter.
func (t Times) Load(step, splitter string) (map[string]time.Duration, error) {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok {
		return nil, err
	}
	out := make(map[string]time.Duration, len(f.UnitsMS))
	for k, v := range f.UnitsMS {
		out[k] = time.Duration(v) * time.Millisecond
	}
	return out, nil
}

// Overhead returns the nearest-rank p75 of the per-package overhead samples recorded for step; ok is false with none.
func (t Times) Overhead(step, splitter string) (time.Duration, bool) {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok || len(f.OverheadMS) == 0 {
		return 0, false
	}
	ms := slices.Sorted(slices.Values(f.OverheadMS))
	return time.Duration(ms[(3*len(ms)+3)/4-1]) * time.Millisecond, true
}

// Layout returns the layout of the last plan recorded for step, nil when none.
func (t Times) Layout(step, splitter string) [][]string {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok {
		return nil
	}
	return f.Layout
}

func (t Times) read(step, splitter string) (timesFile, bool, error) {
	var f timesFile
	data, err := os.ReadFile(t.path(step))
	if errors.Is(err, iofs.ErrNotExist) {
		return f, false, nil
	}
	if err != nil {
		return f, false, fmt.Errorf("read times of %s: %w", step, err)
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return timesFile{}, false, fmt.Errorf("%w %s: %w (the next passing run writes it again)", ErrCorruptTimes, t.path(step), err)
	}
	if f.Splitter != splitter || f.Schema != TimesSchema {
		return timesFile{}, false, nil
	}
	return f, true, nil
}

// Merge writes the units of fresh over those recorded for step, the plan layout unless nil, and appends the overhead
// samples, keeping the latest KeepOverhead, through a unique temporary file, and returns the file path.
func (t Times) Merge(step, splitter string, fresh map[string]time.Duration, layout [][]string, overhead ...time.Duration) (string, error) {
	prev, _, _ := t.read(step, splitter)
	f := timesFile{Schema: TimesSchema, Step: step, Splitter: splitter, UnitsMS: make(map[string]int64, len(prev.UnitsMS)+len(fresh))}
	maps.Copy(f.UnitsMS, prev.UnitsMS)
	f.OverheadMS = slices.Clone(prev.OverheadMS)
	f.Layout, f.Replay = prev.Layout, prev.Replay
	if layout != nil {
		f.Layout = layout
	}
	for _, d := range overhead {
		f.OverheadMS = append(f.OverheadMS, d.Milliseconds())
	}
	if n := len(f.OverheadMS); n > KeepOverhead {
		f.OverheadMS = f.OverheadMS[n-KeepOverhead:]
	}
	for k, v := range fresh {
		f.UnitsMS[k] = v.Milliseconds()
	}
	return t.write(f)
}

// Replayed returns what the test cache replayed in the last full passing run of step, when that run had definition and
// started and ended on tree; none without a tree.
func (t Times) Replayed(step, splitter, definition, tree string) port.Replayed {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok || tree == "" || f.Replay == nil || f.Replay.Definition != definition || f.Replay.Tree != tree {
		return port.Replayed{}
	}
	return port.Replayed{Units: slices.Clone(f.Replay.Units), All: f.Replay.All}
}

// Replay records rep as what the test cache replayed in the last full passing run of step with definition on tree.
func (t Times) Replay(step, splitter, definition, tree string, rep port.Replayed) (string, error) {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok {
		f = timesFile{Schema: TimesSchema, Step: step, Splitter: splitter, UnitsMS: map[string]int64{}}
	}
	f.Replay = &replayRecord{Definition: definition, Tree: tree, Units: slices.Sorted(slices.Values(rep.Units)), All: rep.All}
	return t.write(f)
}

func (t Times) write(f timesFile) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return "", fmt.Errorf("encode times: %w", err)
	}
	if err := os.MkdirAll(t.Root, 0o755); err != nil {
		return "", fmt.Errorf("create %s: %w", t.Root, err)
	}
	path := t.path(f.Step)
	tmp, err := os.CreateTemp(t.Root, filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("write times: %w", err)
	}
	_, werr := tmp.Write(buf.Bytes())
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), 0o644), os.Rename(tmp.Name(), path)); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("write times: %w", err)
	}
	return path, nil
}

func (t Times) path(step string) string {
	return filepath.Join(t.Root, step+".json")
}
