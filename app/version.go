package app

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
)

// Commit and Date are the build commit and UTC build time, set with -ldflags "-X"; the VCS stamp of the build fills them when unset.
var (
	Commit string
	Date   string
)

// BuildInfo is what shinsoku version prints: the release, the commit and time it was built from, the toolchain and the platform.
type BuildInfo struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Dirty    bool   `json:"dirty"`
	Date     string `json:"date"`
	Go       string `json:"go"`
	Platform string `json:"platform"`
}

var versionCommand = command{
	name:    "version",
	summary: "Print the version, commit, build date, Go version and platform.",
	example: "shinsoku version --json",
	options: []option{jsonOption},
}

func (env Env) buildInfo() BuildInfo {
	if env.Build != nil {
		return *env.Build
	}
	b := BuildInfo{Version: Version, Commit: Commit, Date: Date, Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if b.Commit == "" {
					b.Commit = s.Value[:min(len(s.Value), 12)]
				}
			case "vcs.time":
				if b.Date == "" {
					b.Date = s.Value
				}
			case "vcs.modified":
				b.Dirty = s.Value == "true"
			}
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
		return badUsage("version takes no arguments (see shinsoku help version)")
	}
	b := env.buildInfo()
	if *asJSON {
		return printJSON(stdout, b)
	}
	commit := b.Commit
	if b.Dirty {
		commit += " (dirty)"
	}
	fmt.Fprintf(stdout, "shinsoku %s\ncommit    %s\nbuilt     %s\ngo        %s\nplatform  %s\n", b.Version, commit, b.Date, b.Go, b.Platform)
	return nil
}
