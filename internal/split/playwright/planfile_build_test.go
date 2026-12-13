package playwright_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
	"github.com/versatile-sh/vtc/internal/split/playwright/cover"
)

func writeBuild(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlanFileBuildMovedComparesTheBuildTheWayThePlanDid(t *testing.T) {
	step := t.TempDir()
	build := filepath.Join(step, "dist")
	writeBuild(t, build, map[string]string{"index.html": `<script src="/assets/main-AbCd1234.js">`, "assets/main-AbCd1234.js": "run()"})
	snap, err := cover.ReadBuild(build, "dist")
	if err != nil {
		t.Fatal(err)
	}
	file := playwright.File{Build: &playwright.BuildStamp{Dir: "dist", Digest: snap.Build.Digest}}
	if err := file.BuildMoved(step); err != nil {
		t.Fatalf("the same build: %v", err)
	}
	writeBuild(t, build, map[string]string{"index.html": `<script src="/assets/main-WxYz5678.js">`, "assets/main-WxYz5678.js": "run()"})
	if err := file.BuildMoved(step); err != nil {
		t.Fatalf("a rebuild that only renamed the hash: %v", err)
	}
	writeBuild(t, build, map[string]string{"index.html": `<script src="/assets/main-WxYz5678.js">`, "assets/main-WxYz5678.js": "run(); more()"})
	if err := file.BuildMoved(step); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("a changed file: %v", err)
	}
	if err := os.RemoveAll(build); err != nil {
		t.Fatal(err)
	}
	if err := file.BuildMoved(step); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("a missing build: %v", err)
	}
	if err := (playwright.File{}).BuildMoved(step); err != nil {
		t.Fatalf("a plan with no build: %v", err)
	}
}
