package app

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/shinsoku/config/yamlfile"
	"github.com/versatile-sh/shinsoku/port"
)

var configCommand = command{
	name: "config", args: "<check|schema>", example: "shinsoku config check",
	summary: "Check shinsoku.yml with the rules the loader applies, or print its JSON Schema.",
	about: "check loads the file as every other command does and prints every problem with its file, line, key and fix; exit 2 when there is one.\n" +
		"With --json the document (shinsoku.config.check) is on stdout and the error line on stderr, so a caller reads both.\n" +
		"schema prints the JSON Schema editors use for completion and hover; the published copy is docs/shinsoku.schema.json.",
	options: []option{{[]string{"json"}, "", "check: print the verdict as JSON"}, cwdOption},
}

type configCheckDoc struct {
	Schema   string             `json:"schema"`
	File     string             `json:"file"`
	OK       bool               `json:"ok"`
	Gates    int                `json:"gates"`
	Steps    int                `json:"steps"`
	Problems []yamlfile.Problem `json:"problems"`
}

func configCmd(env Env, args []string, stdout io.Writer) error {
	c := configCommand
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	cwd := fs.String("cwd", "", "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return codedUsage(codeUsage, "config takes one of check or schema (see shinsoku config --help)")
	}
	if env, err = env.at(*cwd); err != nil {
		return err
	}
	switch positional[0] {
	case "check":
		return configCheck(env, *asJSON, stdout)
	case "schema":
		data, err := yamlfile.Schema(registryNames(env.Registry))
		if err != nil {
			return err
		}
		_, err = stdout.Write(data)
		return err
	}
	return codedUsage(codeUsage, fmt.Sprintf("config has no subcommand %q: use check or schema", positional[0]))
}

func registryNames(r Registry) yamlfile.Names {
	return yamlfile.Names{Splitters: slices.Sorted(maps.Keys(r.Splitters)), Selectors: slices.Sorted(maps.Keys(r.Selectors))}
}

func configCheck(env Env, asJSON bool, stdout io.Writer) error {
	file := env.Registry.Formats[0].File()
	doc := configCheckDoc{Schema: "shinsoku.config.check/1", File: file, Problems: []yamlfile.Problem{}}
	cfg, err := loadConfig(env)
	switch {
	case errors.Is(err, port.ErrInvalid):
		doc.Problems = yamlfile.Problems(file, err)
	case err != nil:
		return err
	default:
		doc.Gates = len(cfg.Gates)
		for _, g := range cfg.Gates {
			doc.Steps += len(g.Steps)
		}
		doc.Problems = registryProblems(env.Registry, file, cfg)
	}
	doc.OK = len(doc.Problems) == 0
	if asJSON {
		if err := printJSON(stdout, doc); err != nil {
			return err
		}
	}
	if doc.OK {
		if !asJSON {
			fmt.Fprintf(stdout, "%s: ok (gates %d, steps %d)\n", file, doc.Gates, doc.Steps)
		}
		return nil
	}
	return coded(codeInvalid, errors.New(problemsText(doc.Problems)))
}

func registryProblems(r Registry, file string, cfg port.Config) []yamlfile.Problem {
	var out []yamlfile.Problem
	for _, g := range cfg.Gates {
		for _, s := range g.Steps {
			where := "gates." + g.Name + ".steps." + s.ID
			if s.Split != nil {
				if _, ok := r.Splitters[s.Split.By]; !ok {
					out = append(out, unknownName(file, where+".split.by", "splitter", s.Split.By, slices.Sorted(maps.Keys(r.Splitters))))
				}
			}
			if s.Select != nil {
				if _, ok := r.Selectors[s.Select.By]; !ok {
					out = append(out, unknownName(file, where+".select.by", "selector", s.Select.By, slices.Sorted(maps.Keys(r.Selectors))))
				}
			}
		}
	}
	return out
}

func unknownName(file, key, kind, name string, known []string) yamlfile.Problem {
	return yamlfile.Problem{File: file, Key: key, Message: fmt.Sprintf("unknown %s %q", kind, name), Fix: "use one of: " + strings.Join(known, ", ")}
}

func problemsText(ps []yamlfile.Problem) string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		where := p.File
		if p.Line > 0 {
			where = filepath.ToSlash(fmt.Sprintf("%s:%d", p.File, p.Line))
		}
		line := where + ": " + p.Message
		if p.Key != "" {
			line += " [" + p.Key + "]"
		}
		if p.Fix != "" {
			line += " (fix: " + p.Fix + ")"
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}
