package app

import (
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/report/term"
	"github.com/versatile-sh/shinsoku/schema"
)

var jsonOption = option{[]string{"json"}, "", "print JSON"}

type pastRun struct {
	report schema.Report
	dir    port.RunDir
}

func (env Env) pastRuns() ([]pastRun, error) {
	root := env.store().Root
	reports, err := env.store().Reports(nil)
	out := make([]pastRun, len(reports))
	for i, r := range reports {
		out[i] = pastRun{report: r, dir: port.RunDir{Name: r.Name, Path: filepath.Join(root, r.Name)}}
	}
	return out, err
}

func (p pastRun) results(env Env, s schema.StepRun) (port.ShardResults, bool) {
	if s.Results == "" || s.Splitter == "" {
		return port.ShardResults{}, false
	}
	got, err := readResults(env.Registry, s, p.dir)
	return got, err == nil
}

func lastRuns(runs []pastRun, n int) []pastRun {
	if n > 0 && len(runs) > n {
		return runs[len(runs)-n:]
	}
	return runs
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func verdictPaint(p term.Palette, verdict string) string {
	switch verdict {
	case string(schema.StatusPassed), string(schema.StatusUnaffected), "pass":
		return p.Green(verdict)
	case string(schema.StatusFailed), string(schema.StatusTimedOut), "fail":
		return p.Red(verdict)
	}
	return p.Yellow(verdict)
}

func stepWalls(steps []schema.StepRun) (wall, cpu int64) {
	for _, s := range steps {
		wall = max(wall, s.WallMS)
		cpu += s.UserCPUMS + s.SystemCPUMS
	}
	return wall, cpu
}
