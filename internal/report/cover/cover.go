// Package cover merges Go coverage profiles from test shards into one profile.
// A directory of Go 1.20 coverage data is read through go tool covdata textfmt.
package cover

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// ErrFormat is returned when text is not a coverage profile.
var ErrFormat = errors.New("malformed coverage profile")

// ErrMixedMode is returned when profiles use different counter modes.
var ErrMixedMode = errors.New("mixed coverage modes")

// ErrNumStmt is returned when the same block reports two statement counts.
var ErrNumStmt = errors.New("coverage block numStmt disagrees")

// ErrNoProfiles is returned when there is nothing to merge.
var ErrNoProfiles = errors.New("no coverage profiles")

// Mode is set, count or atomic.
type Mode string

// ModeSet records whether a block ran.
const ModeSet Mode = "set"

// ModeCount adds how many times a block ran.
const ModeCount Mode = "count"

// ModeAtomic adds how many times a block ran, counted atomically.
const ModeAtomic Mode = "atomic"

// Block is one covered range in a profile.
type Block struct {
	File                string
	StartLine, StartCol int
	EndLine, EndCol     int
	NumStmt, Count      int
}

// Profile is a coverage profile and the blocks recorded in it.
type Profile struct {
	Mode   Mode
	Blocks []Block
}

type span struct {
	file                string
	startLine, startCol int
	endLine, endCol     int
}

type counted struct {
	numStmt int
	count   int
}

// Parse reads a profile in the text format go test -coverprofile writes.
func Parse(r io.Reader) (Profile, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return Profile{}, err
		}
		return Profile{}, fmt.Errorf("%w: empty profile", ErrFormat)
	}
	mode, err := parseMode(sc.Text())
	if err != nil {
		return Profile{}, err
	}
	var blocks []Block
	for sc.Scan() {
		block, err := parseBlock(sc.Text())
		if err != nil {
			return Profile{}, err
		}
		blocks = append(blocks, block)
	}
	if err := sc.Err(); err != nil {
		return Profile{}, err
	}
	return Profile{Mode: mode, Blocks: blocks}, nil
}

// Format writes p in the text format go test -coverprofile writes, sorted by file and position.
func Format(w io.Writer, p Profile) error {
	if err := validMode(p.Mode); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "mode: %s\n", p.Mode); err != nil {
		return err
	}
	blocks := slices.Clone(p.Blocks)
	slices.SortFunc(blocks, compareBlocks)
	for _, b := range blocks {
		_, err := fmt.Fprintf(w, "%s:%d.%d,%d.%d %d %d\n",
			b.File, b.StartLine, b.StartCol, b.EndLine, b.EndCol, b.NumStmt, b.Count)
		if err != nil {
			return err
		}
	}
	return nil
}

// Merge combines profiles that share one mode into one profile.
// Set keeps the highest count of a block; count and atomic add the counts.
func Merge(profiles []Profile) (Profile, error) {
	if len(profiles) == 0 {
		return Profile{}, ErrNoProfiles
	}
	mode := profiles[0].Mode
	if err := validMode(mode); err != nil {
		return Profile{}, err
	}
	totals := make(map[span]counted)
	for _, profile := range profiles {
		if profile.Mode != mode {
			return Profile{}, fmt.Errorf("%w: %s and %s", ErrMixedMode, mode, profile.Mode)
		}
		for _, block := range profile.Blocks {
			key := span{block.File, block.StartLine, block.StartCol, block.EndLine, block.EndCol}
			have, ok := totals[key]
			if !ok {
				totals[key] = counted{numStmt: block.NumStmt, count: block.Count}
				continue
			}
			if have.numStmt != block.NumStmt {
				return Profile{}, fmt.Errorf("%w: %s has %d and %d", ErrNumStmt, formatSpan(block), have.numStmt, block.NumStmt)
			}
			count, err := fold(mode, have.count, block.Count)
			if err != nil {
				return Profile{}, fmt.Errorf("%s: %w", formatSpan(block), err)
			}
			have.count = count
			totals[key] = have
		}
	}
	blocks := make([]Block, 0, len(totals))
	for key, have := range totals {
		blocks = append(blocks, Block{
			File: key.file, StartLine: key.startLine, StartCol: key.startCol,
			EndLine: key.endLine, EndCol: key.endCol, NumStmt: have.numStmt, Count: have.count,
		})
	}
	slices.SortFunc(blocks, compareBlocks)
	return Profile{Mode: mode, Blocks: blocks}, nil
}

func parseMode(line string) (Mode, error) {
	const prefix = "mode: "
	if !strings.HasPrefix(line, prefix) || len(line) == len(prefix) {
		return "", fmt.Errorf("%w: mode line %q", ErrFormat, line)
	}
	mode := Mode(strings.TrimPrefix(line, prefix))
	if err := validMode(mode); err != nil {
		return "", err
	}
	return mode, nil
}

func validMode(mode Mode) error {
	switch mode {
	case ModeSet, ModeCount, ModeAtomic:
		return nil
	default:
		return fmt.Errorf("%w: mode %q", ErrFormat, mode)
	}
}

func parseBlock(line string) (Block, error) {
	fail := func() (Block, error) {
		return Block{}, fmt.Errorf("%w: block line %q", ErrFormat, line)
	}
	rest, countText, ok := cutLast(line)
	if !ok {
		return fail()
	}
	rest, stmtText, ok := cutLast(rest)
	if !ok {
		return fail()
	}
	count, err := nonNegative(countText)
	if err != nil {
		return fail()
	}
	numStmt, err := nonNegative(stmtText)
	if err != nil {
		return fail()
	}
	colon := strings.LastIndexByte(rest, ':')
	if colon <= 0 || colon == len(rest)-1 {
		return fail()
	}
	file, spec := rest[:colon], rest[colon+1:]
	startText, endText, ok := strings.Cut(spec, ",")
	if !ok {
		return fail()
	}
	startLine, startCol, err := position(startText)
	if err != nil {
		return fail()
	}
	endLine, endCol, err := position(endText)
	if err != nil {
		return fail()
	}
	return Block{
		File: file, StartLine: startLine, StartCol: startCol,
		EndLine: endLine, EndCol: endCol, NumStmt: numStmt, Count: count,
	}, nil
}

func cutLast(s string) (string, string, bool) {
	i := strings.LastIndexByte(s, ' ')
	if i <= 0 || i == len(s)-1 {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

func nonNegative(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, ErrFormat
	}
	return n, nil
}

func position(s string) (int, int, error) {
	lineText, colText, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, ErrFormat
	}
	line, err := nonNegative(lineText)
	if err != nil {
		return 0, 0, err
	}
	col, err := nonNegative(colText)
	if err != nil {
		return 0, 0, err
	}
	return line, col, nil
}

func fold(mode Mode, a, b int) (int, error) {
	if a < 0 || b < 0 {
		return 0, fmt.Errorf("%w: negative count", ErrFormat)
	}
	if mode == ModeSet {
		if a > b {
			return a, nil
		}
		return b, nil
	}
	if a > math.MaxInt-b {
		return 0, fmt.Errorf("%w: count overflow", ErrFormat)
	}
	return a + b, nil
}

func compareBlocks(a, b Block) int {
	if c := strings.Compare(a.File, b.File); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StartLine, b.StartLine); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EndLine, b.EndLine); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StartCol, b.StartCol); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EndCol, b.EndCol); c != 0 {
		return c
	}
	return cmp.Compare(a.NumStmt, b.NumStmt)
}

func formatSpan(b Block) string {
	return fmt.Sprintf("%s:%d.%d,%d.%d", b.File, b.StartLine, b.StartCol, b.EndLine, b.EndCol)
}
