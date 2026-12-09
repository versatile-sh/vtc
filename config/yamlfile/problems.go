package yamlfile

import (
	"regexp"
	"strconv"
	"strings"
)

// Problem is one broken rule of shinsoku.yml: where it is, the key it names, what is wrong and how to fix it.
type Problem struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Key     string `json:"key"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

var (
	lineMark   = regexp.MustCompile(`(?:^|; )line (\d+): `)
	fixTail    = regexp.MustCompile(`\s*\(fix: (.*)\)$`)
	unknownKey = regexp.MustCompile(`unknown key "([^"]+)"`)
	runnerKeyP = regexp.MustCompile(`^"([^"]+)" belongs to the task runner`)
	gateStep   = regexp.MustCompile(`^gate "([^"]+)"(?:, step "([^"]+)")?`)
)

// Problems splits an error of Parse into its problems; the loader reports every unknown key of a file, so there can be several.
func Problems(path string, err error) []Problem {
	if err == nil {
		return nil
	}
	text := strings.TrimPrefix(err.Error(), path+": ")
	marks := lineMark.FindAllStringSubmatchIndex(text, -1)
	if len(marks) == 0 {
		return []Problem{problemOf(path, 0, text)}
	}
	var out []Problem
	if head := strings.TrimSpace(text[:marks[0][0]]); head != "" {
		out = append(out, problemOf(path, 0, head))
	}
	for i, m := range marks {
		end := len(text)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		line, _ := strconv.Atoi(text[m[2]:m[3]])
		out = append(out, problemOf(path, line, text[m[1]:end]))
	}
	return out
}

func problemOf(path string, line int, msg string) Problem {
	p := Problem{File: path, Line: line}
	if m := fixTail.FindStringSubmatch(msg); m != nil {
		p.Fix = m[1]
		msg = strings.TrimSuffix(msg, m[0])
	}
	p.Message = strings.TrimSpace(msg)
	switch {
	case unknownKey.MatchString(msg):
		p.Key = unknownKey.FindStringSubmatch(msg)[1]
	case runnerKeyP.MatchString(msg):
		p.Key = runnerKeyP.FindStringSubmatch(msg)[1]
	case gateStep.MatchString(msg):
		m := gateStep.FindStringSubmatch(msg)
		p.Key = "gates." + m[1]
		if m[2] != "" {
			p.Key += ".steps." + m[2]
		}
	}
	return p
}
