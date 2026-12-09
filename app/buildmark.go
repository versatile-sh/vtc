package app

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/shinsoku/schema"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const builtMarkFile = "shinsoku-built.txt"

type buildMark struct {
	file, module string
	warm         bool
}

func readBuildMark(ctx context.Context, env Env) buildMark {
	out, err := goEnvOutput(ctx, env, nil)
	if err != nil {
		return buildMark{}
	}
	var vars map[string]string
	if json.Unmarshal(out, &vars) != nil {
		return buildMark{}
	}
	cache, gomod := vars["GOCACHE"], vars["GOMOD"]
	if cache == "" || cache == "off" || !filepath.IsAbs(cache) || gomod == "" || gomod == os.DevNull {
		return buildMark{}
	}
	module := modulePath(gomod)
	if module == "" {
		return buildMark{}
	}
	file := filepath.Join(cache, builtMarkFile)
	return buildMark{file: file, module: module, warm: markHolds(file, module)}
}

func modulePath(gomod string) string {
	f, err := os.Open(filepath.Clean(gomod))
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		rest, ok := strings.CutPrefix(strings.TrimSpace(s.Text()), "module")
		if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
			continue
		}
		rest, _, _ = strings.Cut(rest, "//")
		return strings.Trim(strings.TrimSpace(rest), "\"`")
	}
	return ""
}

func markHolds(file, module string) bool {
	f, err := os.Open(filepath.Clean(file))
	if err != nil {
		return false
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if s.Text() == module {
			return true
		}
	}
	return false
}

func (m buildMark) record(report schema.Report) {
	if m.file == "" || m.warm {
		return
	}
	ran := false
	for _, s := range report.Steps {
		if s.Splitter == gotestsplit.Name && s.ReusedFrom == "" && (s.Status == schema.StatusPassed || s.Status == schema.StatusFailed) {
			ran = true
		}
	}
	if !ran {
		return
	}
	f, err := os.OpenFile(filepath.Clean(m.file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(m.module + "\n")
	_ = f.Close()
}
