package app

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"strings"
)

// Version is the build's module version, else devel with the short commit and +dirty, written into every report.
var Version = versionOf(readBuildInfo())

// Commit and Date are the build commit and UTC build time, set with -ldflags "-X"; the VCS stamp fills Commit when unset.
var (
	Commit string
	Date   string
)

// BuildInfo is what vtc version prints: the release, the commit, the build time, the time of the commit when the
// VCS stamp gave it, the toolchain and the platform.
type BuildInfo struct {
	Version    string `json:"version"`
	Commit     string `json:"commit"`
	Dirty      bool   `json:"dirty"`
	Date       string `json:"date"`
	CommitTime string `json:"commit_time,omitempty"`
	Go         string `json:"go"`
	Platform   string `json:"platform"`
}

var versionCommand = command{
	name:    "version",
	summary: "Print the version, commit, build date, Go version and platform.",
	example: "vtc version --json",
	options: []option{jsonOption},
}

func readBuildInfo() *debug.BuildInfo {
	info, _ := debug.ReadBuildInfo()
	return info
}

func versionOf(info *debug.BuildInfo) string {
	if info == nil {
		return "devel"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	out := "devel"
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if s.Value != "" {
				out += "+" + s.Value[:min(len(s.Value), 12)]
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if dirty && strings.Contains(out, "+") {
		out += "+dirty"
	}
	return out
}

func (env Env) buildInfo() BuildInfo {
	if env.Build != nil {
		return *env.Build
	}
	var settings []debug.BuildSetting
	if info, ok := debug.ReadBuildInfo(); ok {
		settings = info.Settings
	}
	return buildFrom(Commit, Date, settings)
}

func buildFrom(commit, date string, settings []debug.BuildSetting) BuildInfo {
	b := BuildInfo{Version: Version, Commit: commit, Date: date, Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	fromVCS := commit == ""
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			if fromVCS {
				b.Commit = s.Value[:min(len(s.Value), 12)]
			}
		case "vcs.time":
			if fromVCS {
				b.CommitTime = s.Value
			}
		case "vcs.modified":
			b.Dirty = fromVCS && s.Value == "true"
		}
	}
	if b.Commit == "" {
		b.Commit = "unknown"
	}
	if b.Date == "" {
		b.Date = "unknown"
	}
	return b
}

func versionCmd(_ context.Context, env Env, args []string, stdout io.Writer) error {
	c := versionCommand
	fs := flagSet(c)
	asJSON := fs.Bool("json", false, "")
	positional, err := parseArgs(c, fs, args)
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return badUsage("version takes no arguments (see vtc help version)")
	}
	b := env.buildInfo()
	if *asJSON {
		return printJSON(stdout, b)
	}
	commit := b.Commit
	if b.Dirty {
		commit += " (dirty)"
	}
	fmt.Fprintf(stdout, "vtc %s\ncommit    %s\n", b.Version, commit)
	if b.CommitTime != "" {
		fmt.Fprintf(stdout, "committed %s\n", b.CommitTime)
	}
	fmt.Fprintf(stdout, "built     %s\ngo        %s\nplatform  %s\n", b.Date, b.Go, b.Platform)
	return nil
}
