//go:build !windows

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

func TestGoTestRunsTheEngineWordsThroughVxtestWithoutTheSelectorWords(t *testing.T) {
	dir := t.TempDir()
	bin, args := filepath.Join(dir, "vxtest"), filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\nprintf '{\"Action\":\"pass\",\"Package\":\"m/a\"}\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, lead := range [][]string{{gotestsplit.EngineWord}, {gotestsplit.EngineWord, gotestsplit.ReuseWord}} {
		var out bytes.Buffer
		env := Env{Now: time.Now, Dir: t.TempDir(), Environ: []string{vxengine.Override + "=" + bin}}
		words := slices.Concat(lead, []string{"-json", "-count=1", "m/a"})
		if code := goTestCmd(t.Context(), env, words, &out, &out); code != 0 || out.String() != "{\"Action\":\"pass\",\"Package\":\"m/a\"}\n" {
			t.Fatalf("%q: exit %d, output %q, want vxtest's", lead, code, out.String())
		}
		raw, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Fields(string(raw))
		at := slices.Index(got, "-cache")
		if at < 0 || at+1 >= len(got) || !strings.HasSuffix(got[at+1], filepath.Join("vtc", "vxtest")) || slices.Index(got, "-build") < 0 || got[slices.Index(got, "-build")+1] != "scheduled" ||
			slices.Contains(got, gotestsplit.EngineWord) || slices.Contains(got, gotestsplit.ReuseWord) {
			t.Fatalf("%q: vxtest got %q, want its cache under the user cache and no selector word", lead, got)
		}
	}
}
