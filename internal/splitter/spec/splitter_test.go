package spec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	lib "github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/splitter/spec"
	"github.com/versatile-sh/vtc/port"
)

const listing = "a_spec.rb\nb_spec.rb\nc_spec.rb\n"

func printing(out string, err error) func(map[string]string) lib.Shell {
	return func(map[string]string) lib.Shell {
		return func(context.Context, string, string) ([]byte, error) { return []byte(out), err }
	}
}

func step(shards int, options map[string][]string) port.Step {
	given := map[string][]string{"list": {"print"}, "command": {"rspec {specs} --out {results}/r.xml"}}
	for k, v := range options {
		given[k] = v
	}
	return port.Step{ID: "api", Run: []string{"rspec"}, Split: &port.Split{By: lib.Name, Shards: shards, Options: given}}
}

func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name := range strings.Lines(listing) {
		if err := os.WriteFile(filepath.Join(dir, strings.TrimSpace(name)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPlanGivesEachSpecToOneShard(t *testing.T) {
	s := spec.Splitter{By: lib.Name, Self: "/opt/vtc", Shell: printing(listing, nil)}
	req := port.SplitRequest{Step: step(2, nil), Times: map[string]time.Duration{"a_spec.rb": 9 * time.Second, "b_spec.rb": time.Second, "c_spec.rb": time.Second}}
	req.Root = project(t)
	p, err := s.Verify(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 2 || !slices.Equal(p.Units.All, []string{"a_spec.rb", "b_spec.rb", "c_spec.rb"}) {
		t.Fatalf("got %+v", p)
	}
	if got := p.Shards[0].Units; !slices.Equal(got, []string{"a_spec.rb"}) {
		t.Errorf("the long spec must run alone, got %v", got)
	}
	req.Units = p.Units
	ran := func(names ...string) port.ShardResults {
		var out port.ShardResults
		for _, n := range names {
			out.Packages = append(out.Packages, port.TestResult{Name: n, Result: lib.Pass})
		}
		return out
	}
	if err := s.Check(t.Context(), req, []port.ShardResults{ran("a_spec.rb"), ran("b_spec.rb", "c_spec.rb")}); err != nil {
		t.Error(err)
	}
	for _, bad := range [][]port.ShardResults{{ran("a_spec.rb"), ran("b_spec.rb")}, {ran("a_spec.rb"), ran("a_spec.rb", "b_spec.rb", "c_spec.rb")}, {ran("a_spec.rb", "x_spec.rb"), ran("b_spec.rb", "c_spec.rb")}} {
		if err := s.Check(t.Context(), req, bad); err == nil || !strings.Contains(err.Error(), "(fix: ") {
			t.Errorf("a spec that is missing, doubled or unplanned must fail with a fix: %+v gave %v", bad, err)
		}
	}
}

func TestOnlyNarrowsThePlan(t *testing.T) {
	s := spec.Splitter{By: lib.Name, Self: "vtc", Shell: printing(listing, nil)}
	p, err := s.Plan(t.Context(), port.SplitRequest{Step: step(3, nil), Root: project(t), Only: []string{"b_spec.rb"}})
	if err != nil || len(p.Shards) != 1 || !slices.Equal(p.Units.All, []string{"b_spec.rb"}) {
		t.Fatalf("got %+v, %v", p, err)
	}
	_, packed, _ := strings.Cut(p.Shards[0].Run[0], ` "$@" -- `)
	packed, _, _ = strings.Cut(packed, " ")
	if got, err := lib.Unpack([]string{packed}); err != nil || len(got) != 3 {
		t.Errorf("a narrowed shard must still know every listed spec, got %v, %v", got, err)
	}
}

func TestARunHasNoShardWithoutASpec(t *testing.T) {
	s := spec.Splitter{By: lib.Name, Self: "vtc", Shell: printing(listing, nil)}
	for asked, want := range map[int]int{2: 2, 8: 3} {
		req := port.SplitRequest{Step: step(asked, nil), Root: project(t), Times: map[string]time.Duration{"a_spec.rb": 0, "b_spec.rb": 0, "c_spec.rb": 0}}
		p, err := s.Verify(t.Context(), req)
		if err != nil || len(p.Shards) != want || slices.ContainsFunc(p.Shards, func(s port.Shard) bool { return len(s.Units) == 0 }) {
			t.Errorf("%d shards asked: got %+v, %v", asked, p.Shards, err)
		}
	}
}

func TestConfigurationErrorsAbortAndListingErrorsFallBack(t *testing.T) {
	s := spec.Splitter{By: lib.Name, Self: "vtc", Shell: printing("", errors.New("exit 3"))}
	_, err := s.Plan(t.Context(), port.SplitRequest{Step: step(2, nil), Root: t.TempDir()})
	if err == nil || errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "exit 3") {
		t.Errorf("a list command that fails must fall back to the unsplit command, got %v", err)
	}
	_, err = s.Plan(t.Context(), port.SplitRequest{Step: step(2, map[string][]string{"command": {"rspec"}}), Root: t.TempDir()})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "(fix: ") {
		t.Errorf("a command with no place for the specs is a configuration error, got %v", err)
	}
}

func TestReadNamesTheTestsOfEachSpec(t *testing.T) {
	data, err := lib.Results{Runner: lib.Name, Specs: []lib.SpecResult{{Path: "a_spec.rb", Tests: []lib.TestResult{{Name: "adds", Result: lib.Pass}, {Name: "later", Result: lib.Skip}}}}}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got, err := spec.Splitter{By: lib.Name}.Read(strings.NewReader(string(data)), nil)
	if err != nil || len(got.Tests) != 2 || len(got.Packages) != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := (spec.Splitter{By: lib.Name}).Read(strings.NewReader("{"), nil); err == nil {
		t.Error("a truncated document must be an error")
	}
}

func TestWholeQuotesItsOptions(t *testing.T) {
	s := spec.Splitter{By: lib.Name, Self: "/opt/my tools/vtc"}
	got, err := s.Whole(step(2, map[string][]string{"list": {"echo \"it's\""}}))
	if err != nil || !strings.Contains(strings.Join(got, "\n"), `'/opt/my tools/vtc' spec whole`) {
		t.Errorf("got %+v, %v", got, err)
	}
}
