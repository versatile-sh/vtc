package app

import (
	"runtime/debug"
	"testing"
)

func TestTheVersionComesFromTheBuildInformation(t *testing.T) {
	stamp := func(rev, modified string) []debug.BuildSetting {
		return []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}}
	}
	for _, c := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"a pseudo-version", &debug.BuildInfo{Main: debug.Module{Version: "v1.0.1-0.20261214184107-e86161526eb4"}}, "v1.0.1-0.20261214184107-e86161526eb4"},
		{"a tagged version", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, "v1.2.3"},
		{"a devel build with a clean commit", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: stamp("e86161526eb4aaaaaaaaaaaaaaaaaaaaaaaaaaaa", "false")}, "devel+e86161526eb4"},
		{"a devel build with a dirty commit", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: stamp("e86161526eb4aaaa", "true")}, "devel+e86161526eb4+dirty"},
		{"a devel build with no stamp", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, "devel"},
		{"an empty module version", &debug.BuildInfo{}, "devel"},
		{"no build information", nil, "devel"},
	} {
		if got := versionOf(c.info); got != c.want {
			t.Errorf("%s: versionOf = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAToolVersionDoesNotRepeatTheVersionItCarries(t *testing.T) {
	same := &debug.BuildInfo{Main: debug.Module{Version: Version}}
	if got, want := formatToolVersion(same, ""), "vtc "+Version; got != want {
		t.Fatalf("formatToolVersion = %q, want %q", got, want)
	}
}
