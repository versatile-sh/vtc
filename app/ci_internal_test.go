package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

type lineExecutor struct{ runs []string }

func (l *lineExecutor) Execute(_ context.Context, inv port.Invocation) port.Outcome {
	l.runs = append(l.runs, inv.Step.Run...)
	return port.Outcome{Status: schema.StatusPassed}
}

func TestAShardCommandOverTheArgumentLimitRunsFromAScript(t *testing.T) {
	ex := &lineExecutor{}
	env := Env{Temp: t.TempDir(), Registry: Registry{Executors: map[string]port.Executor{"local": ex}}}
	names := make([]string, 3000)
	for i := range names {
		names[i] = "TestGenerated" + strings.Repeat("x", 20) + string(rune('a'+i%26)) + strings.Repeat("y", i%7)
	}
	invs := []ci.Invocation{{Packages: []string{"m/small"}}, {Packages: []string{"m/big"}, Run: "^(" + strings.Join(names, "|") + ")$"}}
	dir := t.TempDir()
	var rec ci.Record
	if _, _, err := runShard(t.Context(), env, ciTarget{step: port.Step{ID: "test"}, flags: "-count=1", packageLimit: true}, []ci.Lane{{Invocations: invs}}, dir, 0, false, &rec, nil); err != nil {
		t.Fatal(err)
	}
	if len(ex.runs) != 2 || strings.HasPrefix(ex.runs[0], "sh ") || !strings.HasPrefix(ex.runs[1], "sh '") {
		t.Fatalf("runs: %.120q", ex.runs)
	}
	path := strings.Trim(strings.TrimPrefix(ex.runs[1], "sh "), "'")
	script, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(script), names[2999]) || !strings.HasPrefix(path, dir) {
		t.Fatalf("script %s: %v", path, err)
	}
}

func TestInputsReadsTheTaskDirAndShardUnitsOfARealCIPlan(t *testing.T) {
	plan := ci.Plan{Schema: ci.Schema, Task: "test", Dir: "sub", Shards: []ci.Shard{{Index: 0, Units: []string{"m/b", "m/a"}}, {Index: 1, Units: []string{"m/c TestX"}}}}
	data, err := plan.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var got planShard
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Task != "test" || got.Dir != "sub" || len(got.Shards) != 2 || got.Shards[1].Index != 1 ||
		!slices.Equal(got.Shards[0].Units, []string{"m/b", "m/a"}) || !slices.Equal(got.Shards[1].Units, []string{"m/c TestX"}) {
		t.Fatalf("inputs read %+v from the plan file %s", got, data)
	}
}

func TestToolVersionFallsBackFromVCSToModuleToExecutable(t *testing.T) {
	base := "vtc devel"
	withRev := &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "abc"}, {Key: "vcs.modified", Value: "true"},
	}}
	if got := formatToolVersion("devel", withRev, "hash"); got != base+" abc+dirty hash" {
		t.Fatalf("revision: %s", got)
	}
	module := &debug.BuildInfo{Main: debug.Module{Version: "v0.9.0"}}
	if got := formatToolVersion("devel", module, "hash"); got != base+" v0.9.0" {
		t.Fatalf("module: %s", got)
	}
	for _, ver := range []string{"", "(devel)"} {
		devel := &debug.BuildInfo{Main: debug.Module{Version: ver}}
		if got := formatToolVersion("devel", devel, "deadbeef"); got != base+" deadbeef" {
			t.Fatalf("version %q: %s", ver, got)
		}
	}
	if got := formatToolVersion("devel", nil, ""); got != base {
		t.Fatalf("no identity: %s", got)
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("no build info")
	}
	if got, want := toolVersion(), formatToolVersion(Version, info, executableDigest()); got != want {
		t.Fatalf("toolVersion %q, want %q", got, want)
	}
}

func TestToolVersionHashesTheExecutableOnlyWithoutARevisionOrModuleVersion(t *testing.T) {
	base := "vtc devel"
	refuse := func() string {
		t.Fatal("hashed the executable although the build names its revision or module version")
		return ""
	}
	withRev := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}}}
	if got := toolVersionOf("devel", withRev, refuse); got != base+" abc" {
		t.Fatalf("revision: %s", got)
	}
	if got := toolVersionOf("devel", &debug.BuildInfo{Main: debug.Module{Version: "v0.9.0"}}, refuse); got != base+" v0.9.0" {
		t.Fatalf("module: %s", got)
	}
	dirty := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}, {Key: "vcs.modified", Value: "true"}}}
	first := toolVersionOf("devel", dirty, func() string { return "aaaa" })
	second := toolVersionOf("devel", dirty, func() string { return "bbbb" })
	if first != base+" abc+dirty aaaa" || second != base+" abc+dirty bbbb" || first == second {
		t.Fatalf("two dirty builds at one revision must differ: %q, %q", first, second)
	}
	hashed := 0
	digest := func() string { hashed++; return "deadbeef" }
	for _, info := range []*debug.BuildInfo{nil, {Main: debug.Module{Version: "(devel)"}}} {
		if got := toolVersionOf("devel", info, digest); got != base+" deadbeef" {
			t.Fatalf("no revision: %s", got)
		}
	}
	if hashed != 2 {
		t.Fatalf("hashed %d times for 2 builds without a revision", hashed)
	}
}

func TestDigestFileIsTheSHA256OfTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin")
	body := []byte("vtc-identity")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if digestFile(path) != hex.EncodeToString(sum[:]) {
		t.Fatalf("digest %s", digestFile(path))
	}
	if digestFile(filepath.Join(t.TempDir(), "missing")) != "" {
		t.Fatal("a missing file hashed")
	}
}

func TestIdentityRefusalHintsAtBuildVCSWhenTheToolDiffers(t *testing.T) {
	tool := identityRefusal(1, []string{`tool: "vtc 0.1.0 abc" in the plan, "vtc 0.1.0 def" here`})
	if tool == nil || !strings.Contains(tool.Error(), "-buildvcs") || !strings.Contains(tool.Error(), "shard 1 refused") {
		t.Fatal(tool)
	}
	tree := identityRefusal(0, []string{`tree: "a" in the plan, "b" here`})
	if tree == nil || strings.Contains(tree.Error(), "-buildvcs") || !strings.Contains(tree.Error(), "shard 0 refused") {
		t.Fatal(tree)
	}
}

func TestEmptyShardWarningOnlyWhenShardsOutnumberUnits(t *testing.T) {
	if emptyShardWarning(4, 4) != "" || emptyShardWarning(2, 5) != "" {
		t.Fatal("a plan that can fill its shards warned")
	}
	got := emptyShardWarning(8, 5)
	if got != "vtc: warning: --shards 8 is above the 5 units, so 3 shards will be empty\n" {
		t.Fatalf("warning %q", got)
	}
}

func TestCheckTextAndMarkdownUseNAAndNameAnEmptyShard(t *testing.T) {
	p := ci.Plan{
		Task: "test", Method: "ckk", PredictedMS: 1200, IdealMS: 900, OverheadMS: 300,
		Listing: ci.Listing{Packages: []string{"m/a"}},
		Shards:  []ci.Shard{{Index: 0, Units: []string{"m/a"}, EstimateMS: 0}, {Index: 1, EstimateMS: 0}},
	}
	v := ci.Verdict{Complete: true, Passed: true}
	shards := []shardFiles{{rec: ci.Record{Shard: 0, Passed: true, WallMS: 400}}}
	text := checkText(p, shards, v)
	if strings.Contains(text, "estimate 0s") || !strings.Contains(text, "estimate n/a") {
		t.Fatalf("text:\n%s", text)
	}
	md := checkMarkdown(p, shards, v)
	for _, want := range []string{"ideal_ms", "predicted slowest shard", "empty on purpose", "| 1 | empty on purpose | n/a | n/a |", "| 0 | pass | n/a |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("summary missing %q\n%s", want, md)
		}
	}
	if strings.Contains(md, "estimate 0s") || strings.Contains(md, "| 0s |") {
		t.Fatalf("summary still says 0s\n%s", md)
	}
	timed := p
	timed.Shards = []ci.Shard{{Index: 0, Units: []string{"m/a"}, EstimateMS: 1200}, {Index: 1, Units: []string{"m/b"}, EstimateMS: 500}}
	timed.Listing.Packages = []string{"m/a", "m/b"}
	if strings.Contains(checkText(timed, shards, v), "n/a") {
		t.Fatal("a timed shard was labelled n/a")
	}
}

func TestCheckJUnitWritesAnErrorForAMissingShardAndAUnitThatRanNowhere(t *testing.T) {
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Packages: []string{"m/a", "m/b"}, Shards: 2, Times: timing.File{Schema: timing.Schema, Step: "test", Splitter: ci.Splitter}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	data, err := p.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(planPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	kept := 0
	if len(p.Shards[0].Units) == 0 {
		kept = 1
	}
	stream := []byte("{\"Action\":\"pass\",\"Package\":\"" + p.Shards[kept].Units[0] + "\",\"Elapsed\":0.1}\n")
	shardDir := filepath.Join(dir, "shard")
	if err := os.MkdirAll(shardDir, 0o750); err != nil {
		t.Fatal(err)
	}
	rec := ci.Record{Schema: ci.Schema, Plan: ci.ID(data), Task: p.Task, Shard: kept, Of: len(p.Shards), Identity: p.Identity, Passed: true, WallMS: 100, StreamSHA: ci.StreamDigest(stream), Packages: []ci.Result{{Name: p.Shards[kept].Units[0], Result: "pass"}}}
	raw, err := rec.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shardDir, ci.RecordFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shardDir, ci.StreamFile), stream, 0o600); err != nil {
		t.Fatal(err)
	}
	junitPath := filepath.Join(dir, "junit.xml")
	var stdout strings.Builder
	err = ciCheckCmd(t.Context(), Env{Dir: dir}, []string{planPath, "--junit", junitPath, shardDir}, &stdout)
	if err == nil {
		t.Fatal("a missing shard passed")
	}
	xml, err := os.ReadFile(junitPath)
	if err != nil {
		t.Fatal(err)
	}
	missingShard := 1 - kept
	if len(p.Shards[missingShard].Units) == 0 {
		t.Fatalf("shard %d has no unit to miss: %+v", missingShard, p.Shards)
	}
	wantShard := "shard " + strconv.Itoa(missingShard) + ": no record"
	gone := p.Shards[missingShard].Units[0]
	if !strings.Contains(stdout.String(), wantShard) {
		t.Fatalf("log missing %q\n%s", wantShard, stdout.String())
	}
	for _, want := range []string{"<error ", wantShard, gone + " ran in no shard"} {
		if !strings.Contains(string(xml), want) {
			t.Fatalf("junit missing %q\n%s", want, xml)
		}
	}
}

func TestWriteFileCreatesItsDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "out.txt")
	if err := writeFile(path, []byte("x")); err != nil {
		t.Fatalf("writeFile: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "x" {
		t.Fatalf("read back = %q, %v", got, err)
	}
}

func TestWriteFileWritesThroughASymlinkIntoAnotherDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symlink needs a privilege Windows runners may lack")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "b", "out.txt")
	link := filepath.Join(dir, "a", "out.txt")
	for _, d := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(link, []byte("new")); err != nil {
		t.Fatalf("writeFile through a symlink: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v; want new", got, err)
	}
}

func TestWriteFileWritesToAPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/fd on Windows")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	path := "/dev/fd/" + strconv.FormatUint(uint64(w.Fd()), 10)
	if err := writeFile(path, []byte("piped")); err != nil {
		_ = w.Close()
		t.Fatalf("writeFile %s: %v", path, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil || string(got) != "piped" {
		t.Fatalf("pipe read = %q, %v", got, err)
	}
}

func TestWriteFileRefusesATrailingSeparator(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x") + string(filepath.Separator)
	if err := writeFile(path, []byte("x")); err == nil {
		t.Fatal("writeFile on a path ending in a separator succeeded")
	}
	if _, err := os.Lstat(filepath.Join(dir, "x")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a trailing separator left %s behind: %v", filepath.Join(dir, "x"), err)
	}
}
