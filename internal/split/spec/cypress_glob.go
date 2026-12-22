package spec

import (
	"errors"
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

var (
	errUnread  = errors.New("write it in the Cypress configuration with *, **, ?, [ab], {a,b} and @(a|b), a folder as folder/**, and what must not run in excludeSpecPattern")
	errOutside = errors.New("write it relative to the folder of the step and without ..; if specs live outside that folder, set dir: to one that holds them all and name the configuration in args with --config-file")
)

var (
	manySlashes = regexp.MustCompile(`/{2,}`)
	namePart    = regexp.MustCompile(`^(?:\[([!^]?)([^\[\]\\/{},:"!^-][^\[\]\\/{},:"]*)\]|([@?*+]?)\(([\pL\pN_.-]+(?:\|[\pL\pN_.-]+)*)\)|\\([^\\/A-Za-z0-9])|([^\\"()\[\]{}|]))`)
	ignoresCase = runtime.GOOS == "darwin" || runtime.GOOS == "windows"
)

const (
	firstSurrogate = 0xD800
	privatePlane   = 0xF0000
)

func cypressGlobs(dir string, at bases, rep cypressReport) ([]glob, error) {
	out := make([]glob, 0, len(rep.Include)+len(rep.Exclude))
	for i, p := range slices.Concat(rep.Include, rep.Exclude) {
		option := "specPattern"
		body, neg := strings.CutPrefix(p, "!")
		if i >= len(rep.Include) {
			option, neg = "excludeSpecPattern", true
		}
		g, err := cypressGlob(dir, at, body, neg)
		if err != nil {
			return nil, refuse(fmt.Sprintf("the %s of Cypress holds %q, which vtc cannot read as Cypress does", option, p), err.Error())
		}
		out = append(out, g)
	}
	return out, nil
}

func cypressGlob(dir string, at bases, p string, neg bool) (glob, error) {
	if !neg {
		p = at.within(filepath.ToSlash(p))
	}
	if filepath.IsAbs(p) {
		return glob{}, errOutside
	}
	if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); !neg && err == nil && info.IsDir() {
		p = path.Join(p, "**")
	}
	all, err := expandBraces(p)
	if err != nil || !plainBraces(p) {
		return glob{}, errUnread
	}
	g := glob{neg: neg}
	for _, one := range all {
		text, err := readPath(strings.TrimPrefix(manySlashes.ReplaceAllString(one, "/"), "./"), neg)
		if err != nil {
			return glob{}, err
		}
		re, err := regexp.Compile(`^(?s:` + utf16Units(text) + `)$`)
		if err != nil {
			return glob{}, errUnread
		}
		g.re = append(g.re, re)
	}
	return g, nil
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

func plainBraces(p string) bool {
	var commas []int
	found := false
	for i := 0; i < len(p); i++ {
		switch top := len(commas) - 1; p[i] {
		case '\\':
			i++
		case '{':
			commas, found = append(commas, 0), true
		case ',':
			if top >= 0 {
				commas[top]++
			}
		case '}':
			if top < 0 || commas[top] == 0 {
				return false
			}
			commas = commas[:top]
		}
	}
	return len(commas) == 0 && (!found || !strings.ContainsAny(p, "'\"`") && !strings.Contains(p, "${"))
}

func readPath(p string, hidden bool) (string, error) {
	folder := `[^/.][^/]*`
	if hidden {
		folder = `[^/]+`
	}
	names := slices.CompactFunc(strings.Split(p, "/"), func(a, b string) bool { return a == "**" && b == "**" })
	out, star, onDisk := "", false, !hidden && ignoresCase
	for i, name := range names {
		last := i == len(names)-1
		switch {
		case name == "..", name == "" && i == 0:
			return "", errOutside
		case name == "" || name == "." || i == 0 && name[0] == '!':
			return "", errUnread
		case name == "**" && !last:
			out, onDisk = out+"(?:"+folder+"/)*", false
		case name == "**" && i == 0:
			out = "(?:" + folder + "/)*" + folder
		case name == "**" && star:
			out = strings.TrimSuffix(out, "/") + "(?:/" + folder + ")+"
		case name == "**":
			out = strings.TrimSuffix(out, "/") + "(?:/" + folder + ")*"
		default:
			text, ends, err := readName(name, hidden)
			if err != nil {
				return "", err
			}
			star = ends == '*'
			if onDisk = onDisk && !strings.ContainsAny(name, "*?[("); onDisk {
				text = "(?i:" + text + ")"
			}
			if out += text; !last {
				out += "/"
			}
		}
	}
	return out, nil
}

func readName(name string, hidden bool) (text string, ends byte, err error) {
	filled := false
	for rest := name; rest != ""; {
		m := namePart.FindStringSubmatch(rest)
		if m == nil {
			return "", 0, errUnread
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
				return "", 0, errUnread
			}
			text += "(?:" + strings.ReplaceAll(regexp.QuoteMeta(group), `\|`, "|") + ")" + strings.TrimPrefix(kind, "@")
		case char == "*" && strings.HasPrefix(rest, "*"), char == "?" && ends == ')', char == "+" && (ends == ')' || ends == ']'), char == "!" && strings.HasPrefix(rest, "("):
			return "", 0, errUnread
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
	if !filled {
		return "", 0, errUnread
	}
	return text, ends, nil
}

func repeats(names []string) bool {
	for i, n := range names {
		if slices.Contains(names[:i], n) || len(n) > 1 && strings.Trim(n, n[:1]) == "" {
			return true
		}
	}
	return false
}
