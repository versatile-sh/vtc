package resultcache

import (
	"io/fs"
	"reflect"
	"testing"
)

func TestWindowsVariableNamesKeyAlikeInAnyCase(t *testing.T) {
	upper := envKey([]string{"PATH=C:/bin", "LocalAppData=C:/l", "Shlvl=1", "GitHub_Run_ID=7"}, "windows")
	lower := envKey([]string{"Path=C:/bin", "LOCALAPPDATA=C:/l", "SHLVL=2"}, "windows")
	if !reflect.DeepEqual(upper, lower) || len(upper) != 2 {
		t.Fatalf("windows keys %v and %v: want PATH and LOCALAPPDATA alike in any case, volatile names dropped", upper, lower)
	}
	if got := envNames([]string{"Path=/a", "PATH=/b"}, "linux"); !reflect.DeepEqual(got, []string{"PATH", "Path"}) {
		t.Fatalf("linux names are case-sensitive: %v", got)
	}
}

func TestAJunctionCountsAsALink(t *testing.T) {
	for mode, want := range map[fs.FileMode]bool{
		fs.ModeSymlink: true, fs.ModeIrregular: true, fs.ModeDir: false, 0: false,
	} {
		if got := isLink(mode); got != want {
			t.Errorf("isLink(%v) = %v, want %v", mode, got, want)
		}
	}
}
