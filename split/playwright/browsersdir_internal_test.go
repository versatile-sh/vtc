package playwright

import (
	"path/filepath"
	"testing"
)

func TestBrowsersDirReadsWindowsVariablesInAnyCase(t *testing.T) {
	for _, c := range []struct {
		name    string
		environ []string
		want    string
	}{
		{"LocalAppData", []string{"LocalAppData=C:/Users/u/AppData/Local"}, filepath.Join("C:/Users/u/AppData/Local", "ms-playwright")},
		{"UserProfile", []string{"UserProfile=C:/Users/u"}, filepath.Join("C:/Users/u", "AppData", "Local", "ms-playwright")},
		{"Playwright_Browsers_Path", []string{"Playwright_Browsers_Path=0"}, filepath.Join("core", ".local-browsers")},
	} {
		if got := browsersDir("step", "core", c.environ, "windows"); got != c.want && got != filepath.Join("step", c.want) {
			t.Errorf("%s: browsersDir = %q, want %q", c.name, got, c.want)
		}
	}
	home := filepath.Join(t.TempDir(), "h")
	if got := browsersDir("step", "core", []string{"xdg_cache_home=" + t.TempDir(), "HOME=" + home}, "linux"); got != filepath.Join(home, ".cache", "ms-playwright") {
		t.Errorf("linux names are case-sensitive: browsersDir = %q", got)
	}
}
