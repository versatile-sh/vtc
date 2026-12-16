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
)

// TimesSchema is the version of a times file.
const TimesSchema = 1

// ErrCorruptTimes is returned by Load when a times file cannot be read as one; callers plan as if none were recorded.
var ErrCorruptTimes = errors.New("corrupt times file")

// Times keeps the unit times of each split step in Root, normally .vtc/times, one <step id>.json per step.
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
}

// KeepOverhead is how many of the latest per-package overhead samples a times file keeps.
const KeepOverhead = 20

// Recorded is what one reading of a times file gives a plan: the unit times, the nearest-rank p75 of the per-package overhead
// samples (HasOverhead is false with none) and the layout of the last plan, nil when none.
type Recorded struct {
	Units       map[string]time.Duration
	Overhead    time.Duration
	HasOverhead bool
	Layout      [][]string
}

// Recorded reads the times file of step once; the zero value means nothing was recorded for its splitter.
func (t Times) Recorded(step, splitter string) (Recorded, error) {
	f, ok, err := t.read(step, splitter)
	if err != nil || !ok {
		return Recorded{}, err
	}
	out := Recorded{Units: make(map[string]time.Duration, len(f.UnitsMS)), Layout: f.Layout}
	for k, v := range f.UnitsMS {
		out.Units[k] = time.Duration(v) * time.Millisecond
	}
	if n := len(f.OverheadMS); n > 0 {
		ms := slices.Sorted(slices.Values(f.OverheadMS))
		out.Overhead, out.HasOverhead = time.Duration(ms[(3*n+3)/4-1])*time.Millisecond, true
	}
	return out, nil
}

// Load returns the recorded unit times of step, or none when nothing was recorded for its splitter.
func (t Times) Load(step, splitter string) (map[string]time.Duration, error) {
	r, err := t.Recorded(step, splitter)
	return r.Units, err
}

// Overhead returns the nearest-rank p75 of the per-package overhead samples recorded for step; ok is false with none.
func (t Times) Overhead(step, splitter string) (time.Duration, bool) {
	r, err := t.Recorded(step, splitter)
	return r.Overhead, err == nil && r.HasOverhead
}

// Layout returns the layout of the last plan recorded for step, nil when none.
func (t Times) Layout(step, splitter string) [][]string {
	r, _ := t.Recorded(step, splitter)
	return r.Layout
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
// samples, keeping the latest KeepOverhead, through a unique temporary file, and returns the file path; with nothing new it writes nothing.
func (t Times) Merge(step, splitter string, fresh map[string]time.Duration, layout [][]string, overhead ...time.Duration) (string, error) {
	prev, recorded, _ := t.read(step, splitter)
	if recorded && len(fresh) == 0 && len(overhead) == 0 && (layout == nil || slices.EqualFunc(layout, prev.Layout, slices.Equal[[]string])) {
		return t.path(step), nil
	}
	f := timesFile{Schema: TimesSchema, Step: step, Splitter: splitter, UnitsMS: make(map[string]int64, len(prev.UnitsMS)+len(fresh))}
	maps.Copy(f.UnitsMS, prev.UnitsMS)
	f.OverheadMS = slices.Clone(prev.OverheadMS)
	f.Layout = prev.Layout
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
	path := t.path(step)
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

// Path returns the file that holds the times of step.
func (t Times) Path(step string) string {
	return t.path(step)
}

func (t Times) path(step string) string {
	return filepath.Join(t.Root, step+".json")
}
