package ci

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SelectionSchema is the schema string of the selection document this package reads.
const SelectionSchema = "vtc.selection/1"

const selectionFamily = "vtc.selection/"

// ErrSelection reports a selection document that cannot be used for the plan being made.
var ErrSelection = errors.New("invalid selection")

// SelectorInfo names the tool that made a selection. vtc never interprets it; it copies it into the plan.
type SelectorInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ProofInfo points at the evidence behind a selection. vtc binds it to the plan and never judges it.
type ProofInfo struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest,omitempty"`
}

// SelectionUnit is one selected unit: a package import path and, when set, the top-level tests to run in it.
type SelectionUnit struct {
	ID    string   `json:"id"`
	Tests []string `json:"tests,omitempty"`
}

// SelectionFile is the vtc.selection/1 document an external selector hands to plan --select-from.
type SelectionFile struct {
	Schema   string          `json:"schema"`
	Task     string          `json:"task"`
	Splitter string          `json:"splitter"`
	Head     string          `json:"head"`
	Base     string          `json:"base"`
	All      bool            `json:"all"`
	Units    []SelectionUnit `json:"units"`
	Selector *SelectorInfo   `json:"selector,omitempty"`
	Proof    *ProofInfo      `json:"proof,omitempty"`
}

// Unselected counts what the selection left out of the plan and digests the sorted names.
type Unselected struct {
	Count  int    `json:"count"`
	Digest string `json:"digest"`
}

// Selection is the block a narrowed plan records: who decided, on which commits, with what proof, and what was left out.
type Selection struct {
	Schema     string        `json:"schema"`
	Digest     string        `json:"digest"`
	Head       string        `json:"head"`
	Base       string        `json:"base"`
	All        bool          `json:"all"`
	Empty      bool          `json:"empty"`
	Selector   *SelectorInfo `json:"selector,omitempty"`
	Proof      *ProofInfo    `json:"proof,omitempty"`
	Listed     int           `json:"listed"`
	Selected   int           `json:"selected"`
	Unselected Unselected    `json:"unselected"`
}

// ParseSelection reads a selection document: it refuses an unknown major version, an unknown field, a missing
// required field, a repeated unit or test, and units given together with all.
func ParseSelection(data []byte) (SelectionFile, error) {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return SelectionFile{}, fmt.Errorf("%w: %w", ErrSelection, err)
	}
	rest, ok := strings.CutPrefix(head.Schema, selectionFamily)
	if !ok {
		return SelectionFile{}, fmt.Errorf("%w: schema %q is not %s", ErrSelection, head.Schema, SelectionSchema)
	}
	if major, err := strconv.Atoi(rest); err != nil || major != 1 {
		return SelectionFile{}, fmt.Errorf("%w: schema %q has a major version this vtc does not read, it reads %s", ErrSelection, head.Schema, SelectionSchema)
	}
	var f SelectionFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return SelectionFile{}, fmt.Errorf("%w: %w", ErrSelection, err)
	}
	if dec.More() {
		return SelectionFile{}, fmt.Errorf("%w: data after the document", ErrSelection)
	}
	if err := f.validate(); err != nil {
		return SelectionFile{}, err
	}
	return f, nil
}

func (f SelectionFile) validate() error {
	for _, field := range [][2]string{{"task", f.Task}, {"splitter", f.Splitter}, {"head", f.Head}, {"base", f.Base}} {
		if field[1] == "" {
			return fmt.Errorf("%w: %q is required", ErrSelection, field[0])
		}
	}
	if f.All && len(f.Units) > 0 {
		return fmt.Errorf("%w: all is true, so units must be empty", ErrSelection)
	}
	seen := map[string]bool{}
	for _, u := range f.Units {
		if u.ID == "" {
			return fmt.Errorf("%w: a unit has no id", ErrSelection)
		}
		if seen[u.ID] {
			return fmt.Errorf("%w: unit %q is listed twice", ErrSelection, u.ID)
		}
		seen[u.ID] = true
		if u.Tests != nil && len(u.Tests) == 0 {
			return fmt.Errorf("%w: unit %q has an empty tests list: omit tests to run the whole package", ErrSelection, u.ID)
		}
		tests := map[string]bool{}
		for _, t := range u.Tests {
			if t == "" || strings.ContainsAny(t, " \t\n") || tests[t] {
				return fmt.Errorf("%w: unit %q has an empty, spaced or repeated test name %q", ErrSelection, u.ID, t)
			}
			tests[t] = true
		}
	}
	return nil
}

// SelectionDigest is the digest of the selection file's bytes, which joins the plan identity.
func SelectionDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Check refuses a selection made for another task, another splitter or another commit than the plan's.
func (f SelectionFile) Check(task, splitter, head string) error {
	switch {
	case f.Task != task:
		return fmt.Errorf("%w: it is for task %q, the plan is for %q", ErrSelection, f.Task, task)
	case f.Splitter != splitter:
		return fmt.Errorf("%w: it is for splitter %q, the task splits by %q", ErrSelection, f.Splitter, splitter)
	case head == "" || f.Head != head:
		return fmt.Errorf("%w: selection computed on another commit (%s), the plan is made on %s", ErrSelection, f.Head, shownCommit(head))
	}
	return nil
}

func shownCommit(s string) string {
	if s == "" {
		return "no commit"
	}
	return s
}

// Pick returns the listed packages the selection names, and refuses a unit the listing does not hold.
func (f SelectionFile) Pick(listed []TestFiles) ([]TestFiles, error) {
	if f.All {
		return listed, nil
	}
	byPath := make(map[string]TestFiles, len(listed))
	for _, p := range listed {
		byPath[p.ImportPath] = p
	}
	var out []TestFiles
	for _, u := range f.Units {
		p, ok := byPath[u.ID]
		if !ok {
			return nil, fmt.Errorf("%w: unit %q is not in the task's listing", ErrSelection, u.ID)
		}
		out = append(out, p)
	}
	return out, nil
}

// Narrow returns declared with the tests of each package that names tests cut down to them, the packages that must
// be planned test by test, and the tests left out. It refuses a test the package does not declare.
func (f SelectionFile) Narrow(declared map[string]Declared) (map[string]Declared, []string, []string, error) {
	if f.All {
		return declared, nil, nil, nil
	}
	out := make(map[string]Declared, len(declared))
	for k, v := range declared {
		out[k] = v
	}
	var force, left []string
	for _, u := range f.Units {
		if u.Tests == nil {
			continue
		}
		d := out[u.ID]
		for _, t := range u.Tests {
			if !slices.Contains(d.Tests, t) {
				return nil, nil, nil, fmt.Errorf("%w: test %q is not a top-level test of %q", ErrSelection, t, u.ID)
			}
		}
		for _, t := range d.Tests {
			if !slices.Contains(u.Tests, t) {
				left = append(left, u.ID+" "+t)
			}
		}
		d.Tests = slices.Clone(u.Tests)
		out[u.ID] = d
		force = append(force, u.ID)
	}
	return out, force, left, nil
}

// Block builds the plan's selection block from the file, its digest, the full listing, the selected packages and the
// tests left out of narrowed packages.
func (f SelectionFile) Block(digest string, listed, selected, leftTests []string) Selection {
	var left []string
	for _, p := range listed {
		if !slices.Contains(selected, p) {
			left = append(left, p)
		}
	}
	left = append(left, leftTests...)
	slices.Sort(left)
	h := sha256.New()
	for _, u := range left {
		fmt.Fprintf(h, "%s\n", u)
	}
	return Selection{Schema: f.Schema, Digest: digest, Head: f.Head, Base: f.Base, All: f.All, Empty: !f.All && len(f.Units) == 0,
		Selector: f.Selector, Proof: f.Proof, Listed: len(listed), Selected: len(selected),
		Unselected: Unselected{Count: len(left), Digest: "sha256:" + hex.EncodeToString(h.Sum(nil))}}
}

// Line is the one-line summary of a selection: how many of the listed units run, by whom, on which base, with what proof.
func (s Selection) Line() string {
	by := "an external selector"
	if s.Selector != nil && s.Selector.Name != "" {
		by = strings.TrimSpace(s.Selector.Name + " " + s.Selector.Version)
	}
	base := s.Base
	if len(base) > 12 {
		base = base[:12]
	}
	line := fmt.Sprintf("narrowed: %d of %d units by %s, base %s", s.Selected, s.Listed, by, base)
	if s.All {
		line = fmt.Sprintf("selected all: %d units by %s, base %s", s.Listed, by, base)
	}
	if s.Proof != nil && s.Proof.Ref != "" {
		line += ", proof " + s.Proof.Ref
	}
	return line
}
