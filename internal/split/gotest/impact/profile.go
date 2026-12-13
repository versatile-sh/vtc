package impact

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type block struct {
	file                string
	startLine, startCol int
	endLine, endCol     int
	numStmt, count      int
}

func parseProfile(r io.Reader) ([]block, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("malformed coverage profile: empty")
	}
	mode := strings.TrimPrefix(sc.Text(), "mode: ")
	if mode == sc.Text() || (mode != "set" && mode != "count" && mode != "atomic") {
		return nil, fmt.Errorf("malformed coverage profile: mode %q", sc.Text())
	}
	var blocks []block
	for sc.Scan() {
		b, err := parseBlock(sc.Text())
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, b)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return blocks, nil
}

func parseBlock(line string) (block, error) {
	fail := func() (block, error) {
		return block{}, fmt.Errorf("malformed coverage profile: %q", line)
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
	startText, endText, ok := strings.Cut(rest[colon+1:], ",")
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
	return block{file: rest[:colon], startLine: startLine, startCol: startCol, endLine: endLine, endCol: endCol, numStmt: numStmt, count: count}, nil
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
		return 0, fmt.Errorf("negative")
	}
	return n, nil
}

func position(s string) (int, int, error) {
	lineText, colText, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, fmt.Errorf("position")
	}
	line, err := nonNegative(lineText)
	if err != nil || line == 0 {
		return 0, 0, fmt.Errorf("position")
	}
	col, err := nonNegative(colText)
	if err != nil || col == 0 {
		return 0, 0, fmt.Errorf("position")
	}
	return line, col, nil
}
