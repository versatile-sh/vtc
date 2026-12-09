package app

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/versatile-sh/shinsoku/insight"
	"github.com/versatile-sh/shinsoku/schema"
)

const (
	dashboardFile = "report.html"
	summaryFile   = "summary.md"
	summaryTop    = 5
)

func writeDashboard(env Env, out string, runs int, stdout io.Writer) error {
	recent, err := env.store().Recent(runs, func(r schema.Report) bool { return r.Status != "" })
	if err != nil {
		return err
	}
	var loaded []insight.Run
	if len(recent) > 0 {
		gate := recent[len(recent)-1].Gate
		for _, r := range recent {
			if r.Gate == gate {
				loaded = append(loaded, env.loadRun(r))
			}
		}
	}
	found, err := env.flakyTests()
	if err != nil {
		return err
	}
	flaky := make([]insight.Flaky, len(found))
	for i, f := range found {
		flaky[i] = insight.Flaky{Name: f.Name, Failed: f.Failed, Runs: f.Runs, Source: f.Source}
	}
	d := insight.BuildDashboard(loaded, flaky, insight.DefaultTop)
	if out == "" {
		out = filepath.Join(".shinsoku", "report")
	}
	dir := out
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(env.Dir, dir)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	var page bytes.Buffer
	if err := insight.WriteHTML(&page, d); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, dashboardFile), page.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, summaryFile), []byte(insight.Summary(d.Report, summaryTop)), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "report   %s (%d runs)\nsummary  %s\n", filepath.ToSlash(filepath.Join(out, dashboardFile)), len(loaded), filepath.ToSlash(filepath.Join(out, summaryFile)))
	return nil
}
