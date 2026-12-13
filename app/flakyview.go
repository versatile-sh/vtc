package app

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/report/term"
	"github.com/versatile-sh/vtc/internal/split/ci"
)

var flakyCommand = command{
	name:    "flaky",
	summary: "List the tests that failed and then passed: across runs of one tree, and by rerun in a CI shard.",
	about: "Reads .shinsoku/runs/ and the shard records under " + defaultShardDir + ". A test is flaky when two runs of the same tree\n" +
		"disagree about it, or when a shard rerun labelled it flaky or passes-alone (see shinsoku test --flaky).",
	example: "shinsoku flaky --top 5",
	options: []option{
		{[]string{"top"}, "<n>", "how many tests to show (default " + strconv.Itoa(defaultTop) + ")"},
		jsonOption, cwdOption,
	},
}

type flakyTest struct {
	Name    string    `json:"name"`
	Failed  int       `json:"failed"`
	Runs    int       `json:"runs"`
	Source  string    `json:"source"`
	Last    time.Time `json:"last"`
	Label   string    `json:"label,omitempty"`
	sources map[string]bool
}

func flakyCmd(env Env, args []string, stdout io.Writer) error {
	c := flakyCommand
	fs := flagSet(c)
	top := fs.Int("top", defaultTop, "")
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("flaky takes no arguments (see shinsoku help flaky)")
	}
	if *top < 1 {
		return badUsage("--top must be at least 1")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	found, err := env.flakyTests()
	if err != nil {
		return err
	}
	found = found[:min(len(found), *top)]
	if *asJSON {
		return printJSON(stdout, flakyDoc{Flaky: found})
	}
	if len(found) == 0 {
		fmt.Fprintln(stdout, "no flaky test recorded")
		return nil
	}
	rows := make([][]string, len(found))
	now := env.Now()
	for i, f := range found {
		rows[i] = []string{f.Name, strconv.Itoa(f.Failed) + "/" + strconv.Itoa(f.Runs), f.Source, cmp.Or(f.Label, "-"), term.Ago(now, f.Last)}
	}
	p := term.PaletteFor(stdout, env.Environ)
	term.Table(stdout, p, []term.Col{{Head: "TEST"}, {Head: "FAILED", Right: true}, {Head: "SOURCE"}, {Head: "LABEL"}, {Head: "LAST"}}, rows, nil)
	return nil
}

func (env Env) flakyTests() ([]flakyTest, error) {
	runs, err := env.pastRuns()
	if err != nil {
		return nil, err
	}
	type tally struct {
		pass, fail int
		last       time.Time
	}
	byTree := map[string]map[string]*tally{}
	for _, run := range runs {
		g := run.report.Git
		if g == nil || g.Tree == "" {
			continue
		}
		for _, s := range run.report.Steps {
			got, ok := run.results(env, s)
			if !ok {
				continue
			}
			for _, t := range got.Tests {
				if strings.Contains(strings.TrimPrefix(t.Name, t.Package+"."), "/") || (t.Result != "pass" && t.Result != "fail") {
					continue
				}
				if byTree[g.Tree] == nil {
					byTree[g.Tree] = map[string]*tally{}
				}
				n := byTree[g.Tree][t.Name]
				if n == nil {
					n = &tally{}
					byTree[g.Tree][t.Name] = n
				}
				if t.Result == "fail" {
					n.fail++
				} else {
					n.pass++
				}
				n.last = run.report.Start
			}
		}
	}
	merged := map[string]*flakyTest{}
	upsert := func(name string) *flakyTest {
		if merged[name] == nil {
			merged[name] = &flakyTest{Name: name, sources: map[string]bool{}}
		}
		return merged[name]
	}
	for _, tests := range byTree {
		for name, n := range tests {
			if n.pass == 0 || n.fail == 0 {
				continue
			}
			f := upsert(name)
			f.Failed += n.fail
			f.Runs += n.fail + n.pass
			f.sources["runs"] = true
			if n.last.After(f.Last) {
				f.Last = n.last
			}
		}
	}
	paths, _ := filepath.Glob(filepath.Join(env.Dir, defaultShardDir, "*", ci.RecordFile))
	for _, path := range paths {
		env.addRerunFlaky(path, upsert)
	}
	out := make([]flakyTest, 0, len(merged))
	for _, f := range merged {
		f.Source = strings.Join(slices.Sorted(maps.Keys(f.sources)), "+")
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b flakyTest) int {
		return cmp.Or(cmp.Compare(b.Failed, a.Failed), b.Last.Compare(a.Last), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

func (env Env) addRerunFlaky(path string, upsert func(string) *flakyTest) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return
	}
	rec, err := ci.ParseRecord(data)
	if err != nil || rec.Flaky == nil {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	for _, it := range rec.Flaky.Tests {
		if it.Name == "" || (it.Label != flaky.LabelFlaky && it.Label != flaky.LabelPassesAlone) {
			continue
		}
		f := upsert(it.Package + "." + it.Name)
		f.Failed++
		f.Runs += 1 + it.Runs
		f.Label = it.Label
		f.sources["rerun"] = true
		if info.ModTime().After(f.Last) {
			f.Last = info.ModTime().UTC()
		}
	}
}
