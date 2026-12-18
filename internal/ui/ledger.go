package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	numbersFile  = "numbers.json"
	findingsFile = "findings.json"
	handoffsFile = "handoffs.json"
)

var ledgerMu sync.Mutex

type numbers struct {
	Next int            `json:"next"`
	Runs map[string]int `json:"runs"`
}

// FindingState is what the person decided about a finding: its number, when it opened and whether it was ignored.
type FindingState struct {
	N       int       `json:"n"`
	Opened  time.Time `json:"opened"`
	Ignored bool      `json:"ignored,omitempty"`
}

type findingLedger struct {
	Next     int                     `json:"next"`
	Findings map[string]FindingState `json:"findings"`
}

// Handoff records one prompt given to a coding agent: the finding, the branch the fix lives on, the baseline it must beat
// and the digest of the prompt as it was sent.
type Handoff struct {
	Finding    int       `json:"finding"`
	Key        string    `json:"key"`
	Branch     string    `json:"branch,omitempty"`
	BaselineMS int64     `json:"baseline_ms"`
	PromptSHA  string    `json:"prompt_sha256"`
	At         time.Time `json:"at"`
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, iofs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func number(state string, runs []Run) error {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	path := filepath.Join(state, numbersFile)
	var led numbers
	if err := readJSON(path, &led); err != nil {
		return err
	}
	if led.Runs == nil {
		led.Runs = map[string]int{}
	}
	changed := false
	for i := range runs {
		n, ok := led.Runs[runs[i].ID]
		if !ok {
			led.Next++
			n, changed = led.Next, true
			led.Runs[runs[i].ID] = n
		}
		runs[i].N = n
	}
	if !changed {
		return nil
	}
	return writeJSON(path, led)
}

func loadFindingLedger(state string) (findingLedger, error) {
	var led findingLedger
	err := readJSON(filepath.Join(state, findingsFile), &led)
	if led.Findings == nil {
		led.Findings = map[string]FindingState{}
	}
	return led, err
}

func saveFindingLedger(state string, led findingLedger) error {
	return writeJSON(filepath.Join(state, findingsFile), led)
}

// Handoffs returns the handoffs recorded under state, oldest first.
func Handoffs(state string) ([]Handoff, error) {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	var out []Handoff
	err := readJSON(filepath.Join(state, handoffsFile), &out)
	return out, err
}

// AddHandoff records h under state, replacing an earlier handoff of the same finding.
func AddHandoff(state string, h Handoff) error {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	path := filepath.Join(state, handoffsFile)
	var out []Handoff
	if err := readJSON(path, &out); err != nil {
		return err
	}
	kept := out[:0]
	for _, o := range out {
		if o.Key != h.Key {
			kept = append(kept, o)
		}
	}
	return writeJSON(path, append(kept, h))
}

// SetIgnored marks the finding of key ignored or open again.
func SetIgnored(state, key string, ignored bool) error {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	led, err := loadFindingLedger(state)
	if err != nil {
		return err
	}
	f, ok := led.Findings[key]
	if !ok {
		return fmt.Errorf("no finding %q", key)
	}
	f.Ignored = ignored
	led.Findings[key] = f
	return saveFindingLedger(state, led)
}
