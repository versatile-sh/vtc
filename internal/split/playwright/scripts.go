package playwright

import (
	"path"
	"slices"
	"strings"
)

type scriptEntry struct {
	dir     string
	command string
}

type scriptRun struct {
	ms    map[string]manifest
	texts []string
	args  []string
	seen  map[string]bool
	ok    bool
}

var unfollowed = []string{
	"npm-run-all", "npm-run-all2", "run-s", "run-p", "concurrently", "turbo", "nx", "lerna", "wireit", "rush", "just", "make", "task",
	"foreman", "overmind", "xargs", "eval", "source", ".", "docker", "docker-compose", "podman",
}

var shells = []string{"sh", "bash", "zsh", "dash", "ash"}

var wrappers = []string{"env", "cross-env", "exec", "time", "nice", "command"}

var managerBuiltins = []string{
	"install", "i", "add", "remove", "rm", "uninstall", "un", "update", "up", "upgrade", "publish", "pack", "init", "config", "set", "get", "create",
	"audit", "outdated", "ls", "list", "why", "link", "unlink", "store", "cache", "dedupe", "prune", "rebuild", "patch", "env", "help", "version",
	"view", "info", "login", "logout", "whoami", "bin", "root", "prefix", "fetch", "import", "deploy", "ci", "cit", "doctor", "licenses", "pkg",
	"query", "diff", "search", "ping", "token", "access", "owner", "team", "profile", "org", "fund", "bugs", "repo", "docs", "edit", "explore",
}

var managerExec = []string{"exec", "dlx", "x"}

var managerImplicit = []string{"test", "t", "tst", "start", "stop", "restart"}

var wholeTreeFlags = []string{"-w", "--workspace-root", "--filter", "-F", "--filter-prod", "--workspace", "--workspaces", "-ws", "-r", "--recursive", "--include-workspace-root"}

var dirFlags = []string{"-C", "--dir", "--prefix", "--cwd"}

func reachableScripts(ms map[string]manifest, entries []scriptEntry) (texts, args []string, ok bool) {
	r := &scriptRun{ms: ms, seen: map[string]bool{}, ok: true}
	for _, e := range entries {
		r.line(e.dir, e.command)
	}
	return r.texts, r.args, r.ok
}

func (r *scriptRun) near(dir string) (string, bool) {
	for d := path.Clean(dir); ; d = path.Dir(d) {
		if _, has := r.ms[d]; has {
			return d, true
		}
		if d == "." || d == "/" || strings.HasPrefix(d, "..") {
			return "", false
		}
	}
}

func (r *scriptRun) line(dir, text string) {
	r.texts = append(r.texts, text)
	cmds, ok := shellCommands(text)
	if !ok {
		r.ok = false
		return
	}
	cur := dir
	for _, w := range cmds {
		cur = r.command(cur, w)
	}
}

func (r *scriptRun) command(cur string, w []string) string {
	for len(w) > 0 {
		switch {
		case isAssignment(w[0]):
			w = w[1:]
		case slices.Contains(wrappers, path.Base(w[0])):
			w = w[1:]
		default:
			return r.simple(cur, w)
		}
	}
	return cur
}

func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	return i > 0 && !strings.ContainsAny(w[:i], "/.-:")
}

func (r *scriptRun) simple(cur string, w []string) string {
	name := path.Base(w[0])
	switch {
	case name == "cd" && len(w) == 2 && !strings.ContainsAny(w[1], "$~"):
		return path.Join(cur, w[1])
	case name == "cd" || slices.Contains(unfollowed, name):
		r.ok = false
	case slices.Contains(shells, name):
		r.shell(cur, w[1:])
	case slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, name):
		r.manager(cur, w[1:])
	default:
		r.files(cur, w[1:])
	}
	return cur
}

func (r *scriptRun) shell(cur string, args []string) {
	if i := slices.Index(args, "-c"); i >= 0 && i+1 < len(args) {
		r.line(cur, args[i+1])
		return
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		r.ok = false
		return
	}
	r.files(cur, args[:1])
}

func (r *scriptRun) files(cur string, args []string) {
	for _, a := range args {
		if a == "" || strings.HasPrefix(a, "-") || strings.HasPrefix(a, "/") || strings.ContainsAny(a, "$*?{[") {
			continue
		}
		if p := path.Join(cur, a); !strings.HasPrefix(p, "..") && (strings.Contains(a, "/") || path.Ext(a) != "") {
			r.args = append(r.args, p)
		}
	}
}

func (r *scriptRun) manager(cur string, args []string) {
	dir := cur
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		a := args[i]
		switch {
		case slices.Contains(wholeTreeFlags, a) || strings.HasPrefix(a, "--filter=") || strings.HasPrefix(a, "--workspace="):
			r.ok = false
			return
		case slices.Contains(dirFlags, a) && i+1 < len(args):
			dir = path.Join(dir, args[i+1])
			i += 2
		case slices.ContainsFunc(dirFlags, func(f string) bool { return strings.HasPrefix(a, f+"=") && strings.HasPrefix(f, "--") }):
			dir = path.Join(dir, a[strings.IndexByte(a, '=')+1:])
			i++
		case slices.Contains(dirFlags, a):
			r.ok = false
			return
		default:
			i++
		}
	}
	if i >= len(args) {
		r.ok = false
		return
	}
	pkg, found := r.near(dir)
	if !found {
		r.ok = false
		return
	}
	sub, rest := args[i], args[i+1:]
	switch {
	case slices.Contains([]string{"run", "run-script", "rum", "urn"}, sub):
		j := 0
		for j < len(rest) && strings.HasPrefix(rest[j], "-") && rest[j] != "--" {
			j++
		}
		if j >= len(rest) || rest[j] == "--" {
			r.ok = false
			return
		}
		r.script(pkg, rest[j])
	case slices.Contains(managerExec, sub):
		r.files(dir, rest)
	case slices.Contains(managerImplicit, sub):
		if _, has := r.ms[pkg].Scripts[sub]; has {
			r.script(pkg, sub)
		}
	case slices.Contains(managerBuiltins, sub):
	default:
		if _, has := r.ms[pkg].Scripts[sub]; has {
			r.script(pkg, sub)
		} else {
			r.ok = false
		}
	}
}

func (r *scriptRun) script(pkg, name string) {
	key := pkg + "\x00" + name
	if r.seen[key] {
		return
	}
	r.seen[key] = true
	text, has := r.ms[pkg].Scripts[name]
	if !has {
		r.ok = false
		return
	}
	for _, hook := range []string{"pre" + name, "post" + name} {
		if _, has := r.ms[pkg].Scripts[hook]; has {
			r.script(pkg, hook)
		}
	}
	r.line(pkg, text)
}

func shellCommands(text string) ([][]string, bool) {
	var cmds [][]string
	var word []rune
	var cur []string
	inWord := false
	flushWord := func() {
		if inWord {
			cur = append(cur, string(word))
		}
		word, inWord = nil, false
	}
	flushCmd := func() {
		flushWord()
		if len(cur) > 0 {
			cmds = append(cmds, cur)
		}
		cur = nil
	}
	rs := []rune(text)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			inWord = true
			j := slices.Index(rs[i+1:], '\'')
			if j < 0 {
				return nil, false
			}
			word = append(word, rs[i+1:i+1+j]...)
			i += j + 1
		case c == '"':
			inWord = true
			j := i + 1
			for ; j < len(rs) && rs[j] != '"'; j++ {
				if rs[j] == '`' || (rs[j] == '$' && j+1 < len(rs) && rs[j+1] == '(') {
					return nil, false
				}
				if rs[j] == '\\' && j+1 < len(rs) {
					j++
				}
				word = append(word, rs[j])
			}
			if j >= len(rs) {
				return nil, false
			}
			i = j
		case c == '\\':
			if i+1 >= len(rs) {
				return nil, false
			}
			inWord = true
			i++
			word = append(word, rs[i])
		case c == '`' || c == '(' || c == ')' || (c == '$' && i+1 < len(rs) && (rs[i+1] == '(' || rs[i+1] == '{')):
			return nil, false
		case c == '&' || c == '|' || c == ';' || c == '\n':
			flushCmd()
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		default:
			inWord = true
			word = append(word, c)
		}
	}
	flushCmd()
	return cmds, true
}

func segmentsMatch(pat, p []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if segmentsMatch(pat[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], p[0]); err != nil || !ok {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	return len(p) == 0
}

func globMatches(pattern, dir string) bool {
	pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
	return segmentsMatch(strings.Split(pattern, "/"), strings.Split(dir, "/"))
}

func workspaceMember(patterns []string, dir string) bool {
	member := false
	for _, p := range patterns {
		if neg, ok := strings.CutPrefix(p, "!"); ok {
			if globMatches(neg, dir) {
				member = false
			}
		} else if globMatches(p, dir) {
			member = true
		}
	}
	return member
}
