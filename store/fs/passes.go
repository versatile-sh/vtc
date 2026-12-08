package fs

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/schema"
)

// Passes keeps the last pass of each task in Root, normally .shinsoku/passed, one <gate>/<task>.json per task.
type Passes struct {
	Root string
}

// Load returns the last pass of the task of gate; ok is false when none is recorded or the record is unreadable.
func (p Passes) Load(gate, step string) (schema.Pass, bool) {
	data, err := os.ReadFile(p.path(gate, step))
	if err != nil {
		return schema.Pass{}, false
	}
	var out schema.Pass
	if json.Unmarshal(data, &out) != nil || out.Schema != schema.PassSchema || out.Gate != gate || out.Step != step || out.Files == nil {
		return schema.Pass{}, false
	}
	return out, true
}

// Save replaces the last pass of its task in one rename, so a reader sees the old record or the new one.
func (p Passes) Save(rec schema.Pass) error {
	rec.Schema = schema.PassSchema
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode the last pass of %s: %w", rec.Step, err)
	}
	path := p.path(rec.Gate, rec.Step)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("write the last pass of %s: %w", rec.Step, err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(tmp.Name(), 0o600), os.Rename(tmp.Name(), path)); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("write the last pass of %s: %w", rec.Step, err)
	}
	return nil
}

func (p Passes) path(gate, step string) string {
	return filepath.Join(p.Root, url.PathEscape(gate), url.PathEscape(step)+".json")
}
