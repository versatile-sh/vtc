package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type taskJSON struct {
	ID       string   `json:"id"`
	Run      []string `json:"run"`
	Dir      string   `json:"dir,omitempty"`
	Needs    []string `json:"needs,omitempty"`
	Split    string   `json:"split,omitempty"`
	Select   string   `json:"select,omitempty"`
	Packages []string `json:"packages,omitempty"`
	Listing  string   `json:"listing_error,omitempty"`
}

func lsCmd(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) error {
	c, _ := findCommand("ls")
	fs := flagSet(c)
	withPackages := fs.Bool("packages", false, "")
	asJSON := fs.Bool("json", false, "")
	name := fs.String("gate", "", "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("ls takes no arguments (see shinsoku ls --help)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	cfg, err := loadConfig(env)
	if err != nil {
		return err
	}
	g, err := pickGate(cfg, *name)
	if err != nil {
		return err
	}
	if *withPackages {
		if _, err := validateSplits(ctx, env, g); err != nil {
			return err
		}
	}
	tasks := make([]taskJSON, 0, len(g.Steps))
	for _, s := range g.Steps {
		t := taskJSON{ID: s.ID, Run: s.Run, Dir: s.Dir, Needs: s.Needs}
		if s.Split != nil {
			t.Split = s.Split.By
		}
		if s.Select != nil {
			t.Select = s.Select.By
		}
		if l, ok := env.lister(s); ok && *withPackages {
			if t.Packages, err = l.Packages(ctx, s, env.Dir, nil); err != nil {
				t.Listing = err.Error()
			}
		}
		tasks = append(tasks, t)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(lsDoc{Gate: g.Name, Tasks: tasks})
	}
	width := 0
	for _, t := range tasks {
		width = max(width, len(t.ID))
	}
	fmt.Fprintf(stdout, "%s: %s\n", g.Name, plural(len(tasks), "task"))
	for _, t := range tasks {
		var about []string
		if len(t.Needs) > 0 {
			about = append(about, "needs "+strings.Join(t.Needs, ","))
		}
		if t.Split != "" {
			about = append(about, "split "+t.Split)
		}
		if t.Select != "" {
			about = append(about, "select "+t.Select)
		}
		if t.Dir != "" {
			about = append(about, "dir "+t.Dir)
		}
		about = append(about, "run "+strings.Join(t.Run, "; "))
		fmt.Fprintf(stdout, "  %-*s  %s\n", width, t.ID, strings.Join(about, "  "))
		switch {
		case !*withPackages:
		case t.Listing != "":
			fmt.Fprintf(stdout, "  %-*s  packages: cannot list: %s\n", width, "", t.Listing)
		case t.Split == "" && t.Select == "":
			fmt.Fprintf(stdout, "  %-*s  packages: none (not a Go test task)\n", width, "")
		default:
			fmt.Fprintf(stdout, "  %-*s  %s: %s\n", width, "", plural(len(t.Packages), "package"), strings.Join(t.Packages, " "))
		}
	}
	return nil
}
