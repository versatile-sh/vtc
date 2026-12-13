package cover_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

func buildOf(t *testing.T, files map[string]string) cover.Build {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := cover.ReadBuild(dir, "dist")
	if err != nil {
		t.Fatal(err)
	}
	return snap.Build
}

func app(main, chunk, mainBody, chunkBody string) map[string]string {
	return map[string]string{
		"index.html":                    `<script src="/assets/main-` + main + `.js"></script>`,
		"assets/main-" + main + ".js":   `import("./chunk-` + chunk + `.js");` + mainBody,
		"assets/chunk-" + chunk + ".js": `export const c = 1;` + chunkBody,
		"assets/logo.svg":               `<svg/>`,
	}
}

func TestBuildIsTheSameWhenOnlyTheHashesDiffer(t *testing.T) {
	a := buildOf(t, app("AbCd1234", "Zz9Yx8W7", "run();", ""))
	b := buildOf(t, app("QrSt5678", "Hh1Jj2Kk", "run();", ""))
	if !a.Same(b) {
		t.Fatalf("hashes alone must not change the build: %v", a.Changed(b, 5))
	}
}

func TestBuildDiffersInTheFileWhoseContentChanged(t *testing.T) {
	a := buildOf(t, app("AbCd1234", "Zz9Yx8W7", "run();", ""))
	b := buildOf(t, app("QrSt5678", "Hh1Jj2Kk", "run();", "export const d = 2;"))
	if a.Same(b) {
		t.Fatal("a changed chunk must change the build")
	}
	if got := a.Changed(b, 5); !slices.Equal(got, []string{"assets/chunk.js"}) {
		t.Fatalf("only the chunk differs, got %v", got)
	}
}

func TestBuildDiffersWhenAnImportPointsAtAnotherChunkOfTheSameName(t *testing.T) {
	twins := func(imports, mainHash, firstHash, secondHash string) map[string]string {
		return map[string]string{
			"assets/main-" + mainHash + ".js":         `import "./typescript-` + imports + `.js";`,
			"assets/typescript-" + firstHash + ".js":  `export const lang = "one";`,
			"assets/typescript-" + secondHash + ".js": `export const lang = "two";`,
		}
	}
	a := buildOf(t, twins("AAAA1111", "Mm11Nn22", "AAAA1111", "BBBB2222"))
	same := buildOf(t, twins("CCCC3333", "Oo33Pp44", "CCCC3333", "DDDD4444"))
	swapped := buildOf(t, twins("DDDD4444", "Oo33Pp44", "CCCC3333", "DDDD4444"))
	if !a.Same(same) {
		t.Fatalf("renaming both twins is not a change: %v", a.Changed(same, 5))
	}
	if a.Same(swapped) {
		t.Fatal("importing the other twin must change the build")
	}
}

func TestBuildDiffersWhenAFileIsAddedOrRemoved(t *testing.T) {
	a := buildOf(t, app("AbCd1234", "Zz9Yx8W7", "", ""))
	more := app("AbCd1234", "Zz9Yx8W7", "", "")
	more["assets/extra.css"] = "body{}"
	b := buildOf(t, more)
	if a.Same(b) || !slices.Equal(a.Changed(b, 5), []string{"assets/extra.css"}) {
		t.Fatalf("an added file must show: %v", a.Changed(b, 5))
	}
}

func TestBuildDiffersWhenAFileOfAnotherTypeChangesBytes(t *testing.T) {
	a := buildOf(t, map[string]string{"assets/logo-Ab12Cd34.png": "one"})
	b := buildOf(t, map[string]string{"assets/logo-Ef56Gh78.png": "two"})
	if a.Same(b) {
		t.Fatal("an image with other bytes must change the build")
	}
}

func TestBuildKeepsANameThatIsNotAHash(t *testing.T) {
	a := buildOf(t, map[string]string{"assets/vendor-settings.js": "a", "assets/app-20240101.js": "b"})
	b := buildOf(t, map[string]string{"assets/vendor-settinge.js": "a", "assets/app-20240102.js": "b"})
	if a.Same(b) {
		t.Fatal("a word or a date in a name is not a bundler hash")
	}
}

func TestBuildTakesTheHashOutOfASourceMapName(t *testing.T) {
	a := buildOf(t, map[string]string{"assets/main-AbCd1234.js": "//# sourceMappingURL=main-AbCd1234.js.map", "assets/main-AbCd1234.js.map": "{}"})
	b := buildOf(t, map[string]string{"assets/main-WxYz5678.js": "//# sourceMappingURL=main-WxYz5678.js.map", "assets/main-WxYz5678.js.map": "{}"})
	if !a.Same(b) {
		t.Fatalf("%v", a.Changed(b, 5))
	}
}

func TestReadBuildRefusesASymbolicLinkAndAMissingDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.js"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("a symbolic link needs a privilege on Windows")
	}
	if err := os.Symlink(filepath.Join(dir, "a.js"), filepath.Join(dir, "b.js")); err != nil {
		t.Fatal(err)
	}
	if _, err := cover.ReadBuild(dir, "dist"); err == nil {
		t.Fatal("a symbolic link in the build directory must be refused")
	}
	if _, err := cover.ReadBuild(filepath.Join(dir, "missing"), "dist"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("a missing directory: %v", err)
	}
}

func TestServesTellsTheBuildTheBrowserRan(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "<html></html>", "assets/main-AbCd1234.js": "run()"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := cover.ReadBuild(dir, "dist")
	if err != nil {
		t.Fatal(err)
	}
	const mainSHA = "1ba0a1de5e5b3c9a6b7d3a2b2c0c9d2f0b5d0a8cf9a1c0b7a1c4e7b8e0d3b9a1"
	cases := []struct {
		name    string
		scripts []cover.Served
		want    string
	}{
		{"no script", nil, "no script"},
		{"a script of another origin only", []cover.Served{{URL: "https://cdn.example.com/x.js", SHA: "x"}}, "no script"},
		{"a script that is the file", []cover.Served{{URL: "http://localhost:4000/assets/main-AbCd1234.js", SHA: snap.Raw["assets/main-AbCd1234.js"]}}, ""},
		{"an inline script of the document", []cover.Served{{URL: "http://localhost:4000/", SHA: "inline"}}, ""},
		{"a script with other content", []cover.Served{{URL: "http://localhost:4000/assets/main-AbCd1234.js", SHA: mainSHA}}, "not the file"},
		{"a third party next to the build", []cover.Served{
			{URL: "http://localhost:4000/assets/main-AbCd1234.js", SHA: snap.Raw["assets/main-AbCd1234.js"]},
			{URL: "https://www.youtube-nocookie.com/embed/x", SHA: "y"},
		}, ""},
		{"a script of the same origin the build does not hold", []cover.Served{
			{URL: "http://localhost:4000/assets/main-AbCd1234.js", SHA: snap.Raw["assets/main-AbCd1234.js"]},
			{URL: "http://localhost:4000/src/dev.js", SHA: "z"},
		}, "does not hold it"},
	}
	for _, c := range cases {
		got := snap.Serves(c.scripts)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLoadsNamesTheScriptsOfTheBuildAPageLoaded(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": "<html>", "assets/main-AbCd1234.js": "run()", "assets/main-AbCd1234.css": "body{}"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := cover.ReadBuild(dir, "dist")
	if err != nil {
		t.Fatal(err)
	}
	got := snap.Loads([]string{
		"http://localhost:4000/assets/main-AbCd1234.js?v=1", "http://localhost:4000/assets/main-AbCd1234.css", "http://localhost:4000/",
		"https://www.youtube-nocookie.com/embed/x", "data:text/javascript,1", "http://localhost:4000/assets/main-AbCd1234.js",
	})
	if !slices.Equal(got, []string{"assets/main.js"}) {
		t.Fatalf("only the script of the build, once: %v", got)
	}
	for p, want := range map[string]bool{"assets/main.js": true, "esm/index.mjs": true, "assets/typescript.js~ab12cd": true, "assets/a.cjs#2": true, "assets/main.css": false, "index.html": false} {
		if cover.IsScript(p) != want {
			t.Errorf("IsScript(%q) = %v", p, !want)
		}
	}
}

func TestTwoHashedImagesOfOneNameAreToldApartByTheirBytes(t *testing.T) {
	page := func(ref string) map[string][]byte {
		return map[string][]byte{
			"index.html":            []byte(`<img src="/assets/` + ref + `">`),
			"a/icon-AbCd1234.png":   {1, 2, 3},
			"a/icon-WxYz5678.png":   {9, 8, 7},
			"a/b/icon-Qr12St34.png": {4},
			"a/b/icon-Uv56Wx78.png": {5},
		}
	}
	one, _, err := cover.Normalise(page("a/icon-AbCd1234.png"))
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := cover.Normalise(page("a/icon-WxYz5678.png"))
	if err != nil {
		t.Fatal(err)
	}
	if one["index.html"] == other["index.html"] {
		t.Fatalf("the page names another image, so its digest must differ: %v", one)
	}
}
