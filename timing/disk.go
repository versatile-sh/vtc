package timing

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"time"
)

// Read parses the timing file at path.
// Schema 1, a unit-to-milliseconds map, becomes one passing sample per unit at the Unix epoch.
func Read(path string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path, err)
	}
	return Parse(data)
}

// Parse parses a timing file.
// Schema 1, a unit-to-milliseconds map, becomes one passing sample per unit at the Unix epoch.
func Parse(data []byte) (File, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return File{}, errors.New("timing: empty file")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return File{}, fmt.Errorf("parse timing: %w", err)
	}
	var schema int
	if v, ok := raw["schema"]; ok {
		if err := json.Unmarshal(v, &schema); err != nil {
			return File{}, fmt.Errorf("parse timing: %w", err)
		}
	}
	if _, legacy := raw["units_ms"]; legacy && schema != Schema {
		if schema != 0 && schema != 1 {
			return File{}, fmt.Errorf("timing schema %d", schema)
		}
		return parseLegacy(data)
	}
	if schema != Schema {
		return File{}, fmt.Errorf("timing schema %d", schema)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("parse timing: %w", err)
	}
	normalizeLoaded(&f)
	return f, nil
}

// Bytes encodes f as canonical JSON. The same contents always produce the same bytes.
func (f File) Bytes() ([]byte, error) {
	body := f.canon()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(body); err != nil {
		return nil, fmt.Errorf("encode timing: %w", err)
	}
	return buf.Bytes(), nil
}

// Write stores f at path by writing a temporary file in the same directory and renaming it into place.
// Concurrent writers take an exclusive lock so the file is never torn.
func Write(path string, f File) error {
	if path == "" {
		return errors.New("timing: empty path")
	}
	return withLock(path, func() error {
		return writeAtomic(path, f)
	})
}

// Load reads the timing file at Path. A missing file is an empty timing file.
func (s Store) Load() (File, error) {
	if s.Path == "" {
		return File{}, errors.New("timing: empty path")
	}
	return loadOptional(s.Path)
}

// Record appends the run under an exclusive lock and keeps the Keep most recent samples of each unit.
// The file is replaced by a rename. A zero Keep on Store means DefaultKeep.
func (s Store) Record(run Run) error {
	if s.Path == "" {
		return errors.New("timing: empty path")
	}
	return withLock(s.Path, func() error {
		f, err := loadOptional(s.Path)
		if err != nil {
			return err
		}
		if s.Keep > 0 {
			f.Keep = s.Keep
		}
		if err := f.Record(run); err != nil {
			return err
		}
		return writeAtomic(s.Path, f)
	})
}

func loadOptional(path string) (File, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, iofs.ErrNotExist) {
		return File{Schema: Schema, Keep: DefaultKeep, Units: map[string]Unit{}}, nil
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", path, err)
	}
	return Parse(data)
}

func writeAtomic(path string, f File) error {
	data, err := f.Bytes()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create timing dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create timing temp: %w", err)
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write timing temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write timing temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write timing temp: %w", err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return fmt.Errorf("write timing temp: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace timing file: %w", err)
	}
	ok = true
	return nil
}

func parseLegacy(data []byte) (File, error) {
	var old struct {
		Step     string           `json:"step"`
		Splitter string           `json:"splitter"`
		UnitsMS  map[string]int64 `json:"units_ms"`
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return File{}, fmt.Errorf("parse timing: %w", err)
	}
	f := File{
		Schema:   Schema,
		Keep:     DefaultKeep,
		Step:     old.Step,
		Splitter: old.Splitter,
		Units:    map[string]Unit{},
	}
	at := time.Unix(0, 0).UTC()
	for name, ms := range old.UnitsMS {
		if name == "" {
			return File{}, errors.New("timing: empty unit")
		}
		f.Units[name] = Unit{Samples: []Sample{{
			Milliseconds: ms,
			At:           at,
			Pass:         true,
		}}}
	}
	return f, nil
}

func normalizeLoaded(f *File) {
	f.Schema = Schema
	if f.Keep <= 0 {
		f.Keep = DefaultKeep
	}
	if f.Units == nil {
		f.Units = map[string]Unit{}
	}
	for name, unit := range f.Units {
		for i := range unit.Samples {
			unit.Samples[i].At = unit.Samples[i].At.UTC()
		}
		unit.Samples = trimSamples(unit.Samples, f.Keep)
		f.Units[name] = unit
	}
	for pkg, cost := range f.Build {
		cost.At = cost.At.UTC()
		f.Build[pkg] = cost
	}
	if len(f.Build) == 0 {
		f.Build = nil
	}
	if len(f.Overhead) == 0 {
		f.Overhead = nil
	} else {
		f.Overhead = utcSamples(f.Overhead, f.Keep)
	}
}

func utcSamples(in []Sample, keep int) []Sample {
	out := append([]Sample(nil), in...)
	for i := range out {
		out[i].At = out[i].At.UTC()
	}
	return trimSamples(out, keep)
}

func (f File) canon() File {
	g := File{
		Schema:   Schema,
		Keep:     f.Keep,
		Step:     f.Step,
		Splitter: f.Splitter,
		Plans:    f.Plans,
		Units:    map[string]Unit{},
	}
	if g.Keep <= 0 {
		g.Keep = DefaultKeep
	}
	for name, unit := range f.Units {
		samples := append([]Sample(nil), unit.Samples...)
		for i := range samples {
			samples[i].At = samples[i].At.UTC()
		}
		samples = trimSamples(samples, g.Keep)
		if len(samples) == 0 && unit.Seen == 0 {
			continue
		}
		if samples == nil {
			samples = []Sample{}
		}
		g.Units[name] = Unit{Samples: samples, Seen: unit.Seen}
	}
	if len(f.Overhead) > 0 {
		g.Overhead = utcSamples(f.Overhead, g.Keep)
	}
	if len(f.Build) > 0 {
		g.Build = make(map[string]Cost, len(f.Build))
		for pkg, cost := range f.Build {
			cost.At = cost.At.UTC()
			g.Build[pkg] = cost
		}
	}
	return g
}
