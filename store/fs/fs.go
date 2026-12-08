// Package fs keeps runs under a directory, one folder per run with report.json and steps/<id>.log; a run folder is never reused.
package fs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
)

// ReportFile is the name of the run record inside a run folder.
const ReportFile = "report.json"

// Store implements port.Store under Root, normally .shinsoku/runs.
type Store struct {
	Root string
}

// Create makes a new run folder named name, or name-2, name-3 and so on when the name is taken.
func (s Store) Create(name string) (port.RunDir, error) {
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return port.RunDir{}, fmt.Errorf("create %s: %w", s.Root, err)
	}
	for n := 1; ; n++ {
		candidate := name
		if n > 1 {
			candidate = fmt.Sprintf("%s-%d", name, n)
		}
		path := filepath.Join(s.Root, candidate)
		err := os.Mkdir(path, 0o755)
		if errors.Is(err, iofs.ErrExist) {
			continue
		}
		if err != nil {
			return port.RunDir{}, fmt.Errorf("create run folder: %w", err)
		}
		if err := os.Mkdir(filepath.Join(path, "steps"), 0o755); err != nil {
			return port.RunDir{}, fmt.Errorf("create run folder: %w", err)
		}
		return port.RunDir{Name: candidate, Path: path}, nil
	}
}

// Save writes report.json of dir through a temporary file and a rename.
func (s Store) Save(dir port.RunDir, r schema.Report) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	tmp := filepath.Join(dir.Path, ReportFile+".tmp")
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir.Path, ReportFile)); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

// Load reads a run by folder name, by path to its folder or by path to its report.json.
func (s Store) Load(ref string) (schema.Report, port.RunDir, error) {
	candidates := []string{ref, filepath.Join(s.Root, ref)}
	for _, c := range candidates {
		if filepath.Base(c) == ReportFile {
			c = filepath.Dir(c)
		}
		if _, err := os.Stat(filepath.Join(c, ReportFile)); err == nil {
			return read(c)
		}
	}
	return schema.Report{}, port.RunDir{}, fmt.Errorf("run %q: %w (fix: name a folder of %s or a report.json path)", ref, port.ErrNotFound, s.Root)
}

// Latest reads the run that started last.
func (s Store) Latest() (schema.Report, port.RunDir, error) {
	return s.LatestWhere(nil)
}

// LatestWhere reads the run that started last among those keep accepts; a nil keep accepts every run.
func (s Store) LatestWhere(keep func(schema.Report) bool) (schema.Report, port.RunDir, error) {
	runs, err := s.runs(keep)
	if err != nil {
		return schema.Report{}, port.RunDir{}, err
	}
	if len(runs) == 0 {
		return schema.Report{}, port.RunDir{}, fmt.Errorf("no run in %s: %w (fix: shinsoku run)", s.Root, port.ErrNotFound)
	}
	last := runs[len(runs)-1]
	return last.report, last.dir, nil
}

// Reports reads every run keep accepts, oldest first; a nil keep accepts every run and no run is not an error.
func (s Store) Reports(keep func(schema.Report) bool) ([]schema.Report, error) {
	runs, err := s.runs(keep)
	out := make([]schema.Report, len(runs))
	for i, r := range runs {
		out[i] = r.report
	}
	return out, err
}

// Recent reads at most n runs keep accepts, those with the newest folder names (they start with the UTC start time), oldest first.
func (s Store) Recent(n int, keep func(schema.Report) bool) ([]schema.Report, error) {
	entries, err := os.ReadDir(s.Root)
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	var runs []stored
	for i := len(entries) - 1; i >= 0 && len(runs) < n; i-- {
		if !entries[i].IsDir() {
			continue
		}
		r, d, err := read(filepath.Join(s.Root, entries[i].Name()))
		if err != nil || (keep != nil && !keep(r)) {
			continue
		}
		runs = append(runs, stored{r, d})
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].report.Start.Equal(runs[j].report.Start) {
			return runs[i].report.Start.Before(runs[j].report.Start)
		}
		return runs[i].dir.Name < runs[j].dir.Name
	})
	out := make([]schema.Report, len(runs))
	for i, r := range runs {
		out[i] = r.report
	}
	return out, nil
}

type stored struct {
	report schema.Report
	dir    port.RunDir
}

func (s Store) runs(keep func(schema.Report) bool) ([]stored, error) {
	entries, err := os.ReadDir(s.Root)
	if err != nil && !errors.Is(err, iofs.ErrNotExist) {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	var runs []stored
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		r, d, err := read(filepath.Join(s.Root, e.Name()))
		if err != nil || (keep != nil && !keep(r)) {
			continue
		}
		runs = append(runs, stored{r, d})
	}
	sort.Slice(runs, func(i, j int) bool {
		if !runs[i].report.Start.Equal(runs[j].report.Start) {
			return runs[i].report.Start.Before(runs[j].report.Start)
		}
		return runs[i].dir.Name < runs[j].dir.Name
	})
	return runs, nil
}

const tailBytes = 64 << 10

// Tail returns the last n lines of a file, read from its last 64 KiB.
func Tail(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offset := max(0, info.Size()-tailBytes)
	data := make([]byte, info.Size()-offset)
	if _, err := f.ReadAt(data, offset); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

func read(dir string) (schema.Report, port.RunDir, error) {
	data, err := os.ReadFile(filepath.Join(dir, ReportFile))
	if err != nil {
		return schema.Report{}, port.RunDir{}, fmt.Errorf("read run: %w", err)
	}
	var r schema.Report
	if err := json.Unmarshal(data, &r); err != nil {
		return schema.Report{}, port.RunDir{}, fmt.Errorf("read %s: %w", filepath.Join(dir, ReportFile), err)
	}
	if r.Schema > schema.Version {
		return schema.Report{}, port.RunDir{}, fmt.Errorf("%s has schema %d, newer than %d (fix: upgrade shinsoku): %w", dir, r.Schema, schema.Version, port.ErrInvalid)
	}
	return r, port.RunDir{Name: filepath.Base(dir), Path: dir}, nil
}
