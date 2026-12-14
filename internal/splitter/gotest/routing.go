package gotest

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/port"
)

const modulesNote = "a step with modules runs across them only through shinsoku plan, test and check; here its command runs unsplit, as written"

var listingFlags = []string{"tags", "mod", "modfile", "overlay"}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Rule adds go test words and environment variables to every package it matches: an import path, or a prefix ending in /....
type Rule struct {
	Match string
	Flags []string
	Env   []string
}

// Matches reports whether the rule applies to the package with import path pkg.
func (r Rule) Matches(pkg string) bool {
	if prefix, ok := strings.CutSuffix(r.Match, "/..."); ok {
		return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
	}
	return pkg == r.Match
}

// Routing is where a CI plan lists and runs the packages of a step: the Modules, each a directory under the step's
// directory (none means the step's directory), and the Rules that give some packages their own words and environment.
type Routing struct {
	Modules []string
	Rules   []Rule
}

// Text is the canonical form of the routing, recorded in the plan identity so a shard built from another one is refused.
func (r Routing) Text() string {
	var parts []string
	if len(r.Modules) > 0 {
		parts = append(parts, "modules="+strings.Join(r.Modules, ","))
	}
	for _, rule := range r.Rules {
		if len(rule.Flags) > 0 {
			parts = append(parts, "flags "+rule.Match+"="+strings.Join(rule.Flags, " "))
		}
		for _, e := range rule.Env {
			parts = append(parts, "env "+rule.Match+"="+e)
		}
	}
	return strings.Join(parts, "; ")
}

// Of returns the words and environment that apply to pkg, in the order of the rules.
func (r Routing) Of(pkg string) (flags, env []string) {
	for _, rule := range r.Rules {
		if rule.Matches(pkg) {
			flags, env = append(flags, rule.Flags...), append(env, rule.Env...)
		}
	}
	return flags, env
}

// CIRouting returns the modules and per-package rules of a step, empty for a step that sets none.
func CIRouting(step port.Step) (Routing, error) {
	o, _, err := parseOptions(step)
	if err != nil {
		return Routing{}, err
	}
	return Routing{Modules: o.modules, Rules: o.rules}, nil
}

func parseModules(id string, vals []string) ([]string, error) {
	const fix = "list directories under the step's directory, for example modules: [kit, lint, bench]"
	if len(vals) == 0 {
		return nil, invalid(id, "has an empty modules list", fix)
	}
	seen := map[string]bool{}
	out := make([]string, len(vals))
	for i, v := range vals {
		clean := path.Clean(strings.TrimSpace(v))
		switch {
		case strings.TrimSpace(v) == "" || path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../"):
			return nil, invalid(id, fmt.Sprintf("has the module %q, which is not a directory under the step's directory", v), fix)
		case seen[clean]:
			return nil, invalid(id, fmt.Sprintf("lists the module %q twice", clean), "keep one")
		}
		seen[clean] = true
		out[i] = clean
	}
	return out, nil
}

func splitRule(id, key, entry string) (match, rest string, err error) {
	match, rest, ok := strings.Cut(entry, "=")
	match, rest = strings.TrimSpace(match), strings.TrimSpace(rest)
	if !ok || match == "" || rest == "" || strings.ContainsAny(match, " \t") {
		return "", "", invalid(id, fmt.Sprintf("has the %s entry %q, which is not <import path>=<value>", key, entry), "write it as example.com/m/pkg=value, or example.com/m/dir/...=value for a whole subtree")
	}
	return match, rest, nil
}

func parseRules(id string, o options, flagEntries, envEntries []string) ([]Rule, error) {
	var rules []Rule
	for _, entry := range flagEntries {
		match, words, err := splitRule(id, "package-flags", entry)
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(words)
		s := scan{id: id, where: "package-flags", shell: true, cutTests: o.refusesTimeout()}
		if err := s.fields(fields); err != nil {
			return nil, err
		}
		for _, f := range fields {
			if name, _, _ := flagName(f); slices.Contains(listingFlags, name) {
				return nil, invalid(id, fmt.Sprintf("has the flag %s in package-flags, which also changes the package listing the plan is made from", f), "set it in the step's flags")
			}
		}
		rules = append(rules, Rule{Match: match, Flags: fields})
	}
	for _, entry := range envEntries {
		match, pair, err := splitRule(id, "package-env", entry)
		if err != nil {
			return nil, err
		}
		name, _, ok := strings.Cut(pair, "=")
		switch {
		case !ok || !envName.MatchString(name):
			return nil, invalid(id, fmt.Sprintf("has the package-env entry %q, which is not <import path>=NAME=value", entry), "write it as example.com/m/pkg=NAME=value")
		case name == "GOFLAGS":
			return nil, invalid(id, "sets GOFLAGS in package-env, which the plan identity records for the whole step", "set GOFLAGS in the step's env")
		case strings.ContainsAny(pair, "\n\x00"):
			return nil, invalid(id, fmt.Sprintf("has a line break in the package-env entry for %s", match), "write the value on one line")
		}
		rules = append(rules, Rule{Match: match, Env: []string{pair}})
	}
	return rules, nil
}
