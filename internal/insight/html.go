package insight

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

//go:embed dashboard.html
var page string

const dataMarker = "/*DATA*/"

// WriteHTML writes d as one self-contained HTML file: inline style, script and data, no network and no external asset.
func WriteHTML(w io.Writer, d Dashboard) error {
	before, after, ok := strings.Cut(page, dataMarker)
	if !ok {
		return errors.New("dashboard page has no data marker")
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	for _, part := range []string{before, string(data), after} {
		if _, err := io.WriteString(w, part); err != nil {
			return err
		}
	}
	return nil
}
