package spec_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func TestCypressApartSharesEverySettingButItsOwn(t *testing.T) {
	const settings = "tool/settings.json"
	fill := func(t *testing.T, dir string) string {
		t.Helper()
		for _, name := range []string{settings, "Cypress/cy/production/cache"} {
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(dir), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	home, named := t.TempDir(), fill(t, t.TempDir())
	fill(t, filepath.Join(home, ".config"))
	for name, c := range map[string]struct {
		environ map[string]string
		shared  string
	}{
		"the folder of the user":       {map[string]string{"HOME": home}, filepath.Join(home, ".config")},
		"the one that a variable says": {map[string]string{"HOME": home, "XDG_CONFIG_HOME": named}, named},
		"not a relative one":           {map[string]string{"HOME": home, "XDG_CONFIG_HOME": "config"}, filepath.Join(home, ".config")},
		"a user without a folder":      {map[string]string{"HOME": named}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := spec.CypressApart(t.TempDir(), func(name string) string { return c.environ[name] })
			if err != nil {
				t.Fatal(err)
			}
			own := got["XDG_CONFIG_HOME"]
			if display, set := got["XVFB_DISPLAY_NUM"]; !set || display != "" || len(got) != 2 {
				t.Errorf("want no display from outside and a folder, got %q", got)
			}
			if read, _ := os.ReadFile(filepath.Join(own, settings)); string(read) != c.shared {
				t.Errorf("want the settings of %q, got %q", c.shared, read)
			}
			if err := os.Mkdir(filepath.Join(own, "Cypress"), 0o755); err != nil {
				t.Errorf("Cypress must make its folder anew: %v", err)
			}
		})
	}
}
