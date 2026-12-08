package fs

import "github.com/versatile-sh/shinsoku/schema"

// Ledger keeps the shadow comparisons of a project, one JSON line each, at Path, normally .shinsoku/shadow/ledger.jsonl.
type Ledger struct {
	Path string
}

// Append adds e as one line with a single write to a file opened for appending, so concurrent writers never interleave a line.
func (l Ledger) Append(e schema.ShadowEntry) error {
	return appendLines(l.Path, e)
}

// Load returns every entry in file order, none when the ledger does not exist yet.
func (l Ledger) Load() ([]schema.ShadowEntry, error) {
	return loadLines[schema.ShadowEntry](l.Path)
}
