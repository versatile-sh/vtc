package spec

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	writeAs = "write it in the Cypress configuration with *, **, ?, [ab], {a,b} and @(a|b), and what must not run in excludeSpecPattern"
	keepIn  = "write it relative to the folder of the step and without ..; if specs live outside that folder, set dir: to one that holds them all and name the configuration in args with --config-file"
)

var (
	manySlashes = regexp.MustCompile(`/{2,}`)
	everyFolder = regexp.MustCompile(`^\*\*((?:\.\w+)+)$`)
	namePart    = regexp.MustCompile(`^(?:\[([!^]?)([^\[\]\\/{},:"!^-][^\[\]\\/{},:"]*)\]|([@?*+]?)\(([\pL\pN_.-]+(?:\|[\pL\pN_.-]+)*)\)|\\([^\\/A-Za-z0-9])|([^\\"()\[\]{}|]))`)
	ignoresCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"
)

const (
	firstSurrogate = 0xD800
	privatePlane   = 0xF0000
)

type cypressGlob struct {
	neg            bool
	files, folders *regexp.Regexp
	fixed          []string
}

func cypressGlobs(dir string, at bases, rep cypressReport) ([]cypressGlob, error) {
	var out []cypressGlob
	for i, p := range slices.Concat(rep.Include, rep.Exclude) {
		option := "specPattern"
		body, neg := strings.CutPrefix(p, "!")
		if i >= len(rep.Include) {
			option, neg = "excludeSpecPattern", true
		}
		all, err := readPattern(dir, at, body, neg)
		if err != nil {
			return nil, fmt.Errorf("%w: the %s of Cypress holds %q, and %w", ErrInvalidInput, option, p, err)
		}
		out = append(out, all...)
	}
	return out, nil
}

func unread(part, fix string) error {
	return fmt.Errorf("vtc cannot read %q in it as Cypress does (fix: %s)", part, fix)
}

func readPattern(dir string, at bases, p string, neg bool) ([]cypressGlob, error) {
	if !neg {
		p = at.within(filepath.ToSlash(p))
	}
	if filepath.IsAbs(p) {
		return nil, unread(p, keepIn)
	}
	if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); !neg && err == nil && info.IsDir() {
		p = path.Join(p, "**")
	}
	if odd := oddBraces(p); odd != "" {
		return nil, unread(odd, writeAs)
	}
	all, err := expandBraces(p)
	if err != nil {
		return nil, unread(p, "write it with fewer alternatives in braces")
	}
	out := make([]cypressGlob, 0, len(all))
	for _, one := range all {
		one = strings.TrimPrefix(manySlashes.ReplaceAllString(one, "/"), "./")
		one = everyFolder.ReplaceAllString(one, "**/*$1")
		g := cypressGlob{neg: neg, fixed: fixedNames(one)}
		if g.files, err = compilePath(one, neg, !neg && ignoresCase); err == nil && neg && closesFolders(one) {
			g.folders, err = compilePath(one, false, false)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func fixedNames(p string) []string {
	names := strings.Split(utf16Units(p), "/")
	glob := func(name string) bool { return strings.ContainsAny(name, "*[(") }
	if n := slices.IndexFunc(names, glob); n >= 0 && !strings.Contains(p, `\`) {
		return names[:n]
	}
	return names
}

func closesFolders(p string) bool {
	return !strings.ContainsAny(p, `?[(\!`) && !strings.Contains(path.Base(p), "*")
}

func compilePath(p string, hidden, fold bool) (*regexp.Regexp, error) {
	text, err := readPath(p, hidden, fold)
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile(`^(?s:` + utf16Units(text) + `)$`)
	if err != nil {
		return nil, unread(p, writeAs)
	}
	return re, nil
}

func chooses(all []cypressGlob, file string) bool {
	file = utf16Units(file)
	for i, in := range all {
		if in.neg || !in.files.MatchString(file) {
			continue
		}
		names := in.spell(strings.Split(file, "/"))
		if !slices.ContainsFunc(all[i+1:], func(out cypressGlob) bool { return out.neg && out.removes(names, len(in.fixed)) }) {
			return true
		}
	}
	return false
}

func (g cypressGlob) spell(names []string) []string {
	for i, name := range g.fixed[:min(len(g.fixed), len(names))] {
		if strings.EqualFold(name, names[i]) {
			names[i] = name
		}
	}
	return names
}

func (g cypressGlob) removes(names []string, fixed int) bool {
	for n := fixed + 1; g.folders != nil && n < len(names); n++ {
		if g.folders.MatchString(strings.Join(names[:n], "/")) {
			return true
		}
	}
	return g.files.MatchString(strings.Join(names, "/"))
}

func utf16Units(s string) string {
	var out strings.Builder
	for _, u := range utf16.Encode([]rune(s)) {
		r := rune(u)
		if r >= firstSurrogate {
			r += privatePlane
		}
		out.WriteRune(r)
	}
	return out.String()
}

func (b bases) within(p string) string {
	for _, base := range b {
		if rest, ok := strings.CutPrefix(p, filepath.ToSlash(base)+"/"); ok {
			return rest
		}
		if p == filepath.ToSlash(base) {
			return ""
		}
	}
	return p
}

func oddBraces(p string) string {
	var open, commas []int
	for i := 0; i < len(p); i++ {
		switch top := len(open) - 1; p[i] {
		case '\\':
			i++
		case '{':
			open, commas = append(open, i), append(commas, 0)
		case ',':
			if top >= 0 {
				commas[top]++
			}
		case '}':
			if top < 0 {
				return "}"
			}
			if braces := p[open[top] : i+1]; commas[top] == 0 || strings.Contains(braces, "..") {
				return braces
			}
			if strings.ContainsAny(p, "'\"`") || strings.Contains(p, "${") {
				return p
			}
			open, commas = open[:top], commas[:top]
		}
	}
	if len(open) > 0 {
		return p[open[0]:]
	}
	return ""
}

func readPath(p string, hidden, fold bool) (string, error) {
	folder := `[^/.][^/]*`
	if hidden {
		folder = `[^/]+`
	}
	names := slices.CompactFunc(strings.Split(p, "/"), func(a, b string) bool { return a == "**" && b == "**" })
	out, star := "", false
	for i, name := range names {
		last := i == len(names)-1
		switch {
		case name == "" && i == 0:
			return "", unread(p, keepIn)
		case name == "..":
			return "", unread(name, keepIn)
		case name == "":
			return "", unread(p, writeAs)
		case name == "." || i == 0 && name[0] == '!':
			return "", unread(name, writeAs)
		case name == "**" && !last:
			out, fold = out+"(?:"+folder+"/)*", false
		case name == "**" && i == 0:
			out = "(?:" + folder + "/)*" + folder
		case name == "**" && star:
			out = strings.TrimSuffix(out, "/") + "(?:/" + folder + ")+"
		case name == "**":
			out = strings.TrimSuffix(out, "/") + "(?:/" + folder + ")*"
		default:
			text, ends, ok := readName(name, hidden)
			if !ok {
				return "", unread(name, writeAs)
			}
			star = ends == '*'
			if fold = fold && !strings.ContainsAny(name, "*?[("); fold {
				text = "(?i:" + text + ")"
			}
			if out += text; !last {
				out += "/"
			}
		}
	}
	return out, nil
}

func readName(name string, hidden bool) (text string, ends byte, ok bool) {
	if strings.Contains(name, "***") || strings.Contains(name, "**") && strings.ContainsAny(name, `([\`) {
		return "", 0, false
	}
	name = strings.ReplaceAll(name, "**", "*")
	filled := false
	for rest := name; rest != ""; {
		m := namePart.FindStringSubmatch(rest)
		if m == nil {
			return "", 0, false
		}
		first := rest == name && !hidden
		rest = rest[len(m[0]):]
		neg, set, kind, group, char := m[1], m[2], m[3], m[4], m[6]
		filled = filled || kind != "?" && kind != "*"
		switch {
		case set != "" && neg != "":
			text += "[^/" + set + "]"
		case set != "" && strings.ContainsAny(set, "-*+?.^$(|)"):
			text += "[" + set + "]"
		case set != "":
			text += "(?:" + regexp.QuoteMeta(m[0]) + "|[" + set + "])"
		case group != "":
			names := strings.Split(group, "|")
			if kind == "" && len(names) == 1 || (kind == "+" || kind == "*") && repeats(names) {
				return "", 0, false
			}
			text += "(?:" + strings.ReplaceAll(regexp.QuoteMeta(group), `\|`, "|") + ")" + strings.TrimPrefix(kind, "@")
		case char == "?" && ends == ')', char == "+" && (ends == ')' || ends == ']'), char == "!" && strings.HasPrefix(rest, "("):
			return "", 0, false
		case char == "*" && first && (rest == "" || rest[0] == '.'):
			text += `[^/.][^/]*`
		case char == "*" && first:
			text += `(?:[^/.][^/]*)?`
		case char == "*":
			text += `[^/]*`
		case char == "?" && first:
			text += `[^/.]`
		case char == "?":
			text += `[^/]`
		default:
			text += regexp.QuoteMeta(m[5] + char)
		}
		if ends = m[0][len(m[0])-1]; m[5] != "" {
			ends = 0
		}
	}
	return text, ends, filled
}

func repeats(names []string) bool {
	for i, n := range names {
		if slices.Contains(names[:i], n) || len(n) > 1 && strings.Trim(n, n[:1]) == "" {
			return true
		}
	}
	return false
}
