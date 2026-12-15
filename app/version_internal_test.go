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

func TestAToolVersionKeepsARealModuleVersionAsTheIdentifierAndHashesEverythingElse(t *testing.T) {
	pseudo := "v1.0.1-0.20261214184107-e86161526eb4"
	refuse := func() string {
		t.Fatal("hashed the executable although the version names the build")
		return ""
	}
	hashed := func() string { return "deadbeef" }
	for _, c := range []struct {
		name    string
		version string
		info    *debug.BuildInfo
		digest  func() string
		want    string
	}{
		{"a clean pseudo-version", pseudo, &debug.BuildInfo{Main: debug.Module{Version: pseudo}}, refuse, "vtc " + pseudo},
		{"a tagged version", "v1.2.3", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, refuse, "vtc v1.2.3"},
		{"a dirty pseudo-version", pseudo + "+dirty", &debug.BuildInfo{Main: debug.Module{Version: pseudo + "+dirty"}}, hashed, "vtc " + pseudo + " " + pseudo + "+dirty deadbeef"},
		{"devel with a commit", "devel+abc", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, hashed, "vtc devel deadbeef"},
		{"devel", "devel", &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, hashed, "vtc devel deadbeef"},
		{"an empty module version", "devel", &debug.BuildInfo{}, hashed, "vtc devel deadbeef"},
		{"no build information", "devel", nil, hashed, "vtc devel deadbeef"},
	} {
		if got := toolVersionOf(c.version, c.info, c.digest); got != c.want {
			t.Errorf("%s: toolVersionOf = %q, want %q", c.name, got, c.want)
		}
	}
}
