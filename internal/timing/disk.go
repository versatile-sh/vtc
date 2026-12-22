package timing

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

// ReadStep returns the task a timing file at path holds, reading no unit, so its validity is known before a merge.
func ReadStep(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	var head struct {
		Schema int    `json:"schema"`
		Step   string `json:"step"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &head); err != nil {
		return "", fmt.Errorf("parse timing: %w", err)
	}
	if head.Schema != Schema && head.Schema != 0 && head.Schema != 1 {
		return "", fmt.Errorf("timing schema %d", head.Schema)
	}
	return head.Step, nil
}

// Parse parses a timing file in one pass.
// Schema 1, a unit-to-milliseconds map, becomes one passing sample per unit at the Unix epoch.
func Parse(data []byte) (File, error) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return File{}, errors.New("timing: empty file")
	}
	var in struct {
		File
		UnitsMS map[string]int64 `json:"units_ms"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return File{}, fmt.Errorf("parse timing: %w", err)
	}
	schema := in.Schema
	if in.UnitsMS != nil && schema != Schema {
		if schema != 0 && schema != 1 {
			return File{}, fmt.Errorf("timing schema %d", schema)
		}
		return legacy(in.Step, in.Splitter, in.UnitsMS)
	}
	if schema != Schema {
		return File{}, fmt.Errorf("timing schema %d", schema)
	}
	f := in.File
	normalizeLoaded(&f)
	return f, nil
}

// Bytes encodes f as canonical JSON, one unit per line. The same contents always produce the same bytes.
func (f File) Bytes() ([]byte, error) {
	var buf bytes.Buffer
	if err := f.encode(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (f File) encode(w io.Writer) error {
	g := f.canonHead()
	bw := bufio.NewWriterSize(w, 1<<16)
	var val bytes.Buffer
	enc := json.NewEncoder(&val)
	enc.SetEscapeHTML(false)
	put := func(v any) error {
		val.Reset()
		if err := enc.Encode(v); err != nil {
			return fmt.Errorf("encode timing: %w", err)
		}
		_, err := bw.Write(bytes.TrimSuffix(val.Bytes(), []byte("\n")))
		return err
	}
	field := func(name string, v any) error {
		if _, err := fmt.Fprintf(bw, ",\n  %q: ", name); err != nil {
			return err
		}
		return put(v)
	}
	fmt.Fprintf(bw, "{\n  \"schema\": %d,\n  \"keep\": %d", g.Schema, g.Keep)
	if g.Step != "" {
		if err := field("step", g.Step); err != nil {
			return err
		}
	}
	if g.Splitter != "" {
		if err := field("splitter", g.Splitter); err != nil {
			return err
		}
	}
	if g.Plans != 0 {
		if err := field("plans", g.Plans); err != nil {
			return err
		}
	}
	_, _ = bw.WriteString(",\n  \"units\": {")
	sep := "\n    "
	for _, name := range slices.Sorted(maps.Keys(f.Units)) {
		unit, ok := canonUnit(f.Units[name], g.Keep)
		if !ok {
			continue
		}
		_, _ = bw.WriteString(sep)
		sep = ",\n    "
		if err := put(name); err != nil {
			return err
		}
		_, _ = bw.WriteString(": ")
		if err := put(unit); err != nil {
			return err
		}
	}
	if sep == "\n    " {
		_, _ = bw.WriteString("}")
	} else {
		_, _ = bw.WriteString("\n  }")
	}
	if g.Build != nil {
		if err := field("build", g.Build); err != nil {
			return err
		}
	}
	if g.Overhead != nil {
		if err := field("overhead", g.Overhead); err != nil {
			return err
		}
	}
	if g.Startup != nil {
		if err := field("startup", g.Startup); err != nil {
			return err
		}
	}
	if g.Machines != nil {
		if err := field("machines", g.Machines); err != nil {
			return err
		}
	}
	_, _ = bw.WriteString("\n}\n")
	return bw.Flush()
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

// Update holds the lock of path while fn builds the file from its inputs, then writes it there atomically when fn
// returns ok; nothing is written otherwise.
func Update(path string, fn func() (File, bool, error)) error {
	return withLock(path, func() error {
		f, ok, err := fn()
		if err != nil || !ok {
			return err
		}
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
	if err := f.encode(tmp); err != nil {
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

func legacy(step, splitter string, unitsMS map[string]int64) (File, error) {
	f := File{
		Schema:   Schema,
		Keep:     DefaultKeep,
		Step:     step,
		Splitter: splitter,
		Units:    map[string]Unit{},
	}
	at := time.Unix(0, 0).UTC()
	for name, ms := range unitsMS {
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
		unit.Last = unit.Last.utc()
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
	if len(f.Startup) == 0 {
		f.Startup = nil
	} else {
		f.Startup = utcSamples(f.Startup, f.Keep)
	}
	f.Machines = canonMachines(f.Machines)
}

func (o *Outcome) utc() *Outcome {
	if o == nil {
		return nil
	}
	return &Outcome{At: o.At.UTC(), Result: o.Result}
}

func utcSamples(in []Sample, keep int) []Sample {
	out := append([]Sample(nil), in...)
	for i := range out {
		out[i].At = out[i].At.UTC()
	}
	return trimSamples(out, keep)
}

func canonUnit(unit Unit, keep int) (Unit, bool) {
	samples := append([]Sample(nil), unit.Samples...)
	for i := range samples {
		samples[i].At = samples[i].At.UTC()
	}
	samples = trimSamples(samples, keep)
	if len(samples) == 0 && unit.Seen == 0 && !unit.NoCut && unit.Last == nil {
		return Unit{}, false
	}
	if samples == nil {
		samples = []Sample{}
	}
	return Unit{Samples: samples, Seen: unit.Seen, NoCut: unit.NoCut, Last: unit.Last.utc()}, true
}

func (f File) canonHead() File {
	g := File{Schema: Schema, Keep: f.Keep, Step: f.Step, Splitter: f.Splitter, Plans: f.Plans}
	if g.Keep <= 0 {
		g.Keep = DefaultKeep
	}
	if len(f.Overhead) > 0 {
		g.Overhead = utcSamples(f.Overhead, g.Keep)
	}
	if len(f.Startup) > 0 {
		g.Startup = utcSamples(f.Startup, g.Keep)
	}
	g.Machines = canonMachines(f.Machines)
	if len(f.Build) > 0 {
		g.Build = make(map[string]Cost, len(f.Build))
		for pkg, cost := range f.Build {
			cost.At = cost.At.UTC()
			g.Build[pkg] = cost
		}
	}
	return g
}
