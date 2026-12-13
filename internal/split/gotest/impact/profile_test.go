package impact

import (
	"strings"
	"testing"
)

func TestParseProfileReadsSetBlocks(t *testing.T) {
	raw := "mode: set\n" +
		"example.com/m/a/a.go:3.21,3.31 1 1\n" +
		"example.com/m/a/a.go:5.24,5.34 1 0\n"
	blocks, err := parseProfile(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0].count != 1 || blocks[1].count != 0 || blocks[0].startLine != 3 || blocks[0].startCol != 21 {
		t.Fatalf("%+v", blocks)
	}
	if blocks[0].file != "example.com/m/a/a.go" || blocks[0].numStmt != 1 || blocks[1].endCol != 34 {
		t.Fatalf("%+v", blocks)
	}
}

func TestParseProfileRejectsMalformedInput(t *testing.T) {
	for _, raw := range []string{"", "mode: pie\n", "mode: set\nbad line\n", "mode: set\na.go:1.1,2.2 -1 1\n"} {
		if _, err := parseProfile(strings.NewReader(raw)); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	blocks, err := parseProfile(strings.NewReader("mode: set\n"))
	if err != nil || len(blocks) != 0 {
		t.Fatalf("empty profile: %v %v", blocks, err)
	}
}
