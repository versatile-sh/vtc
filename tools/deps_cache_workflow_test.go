package tools_test

import (
	"regexp"
	"strings"
	"testing"
)

func TestTheGoMatrixExampleWarmsAndRestoresTheDependenciesUnlessOptedOutAndNoShardWaitsForTheWarmJob(t *testing.T) {
	workflow := read(t, "../examples/workflows/go-matrix.yml")
	for _, want := range []string{
		"  deps:\n    if: ${{ vars.VTC_DEPS_CACHE != 'off' }}\n    continue-on-error: true",
		"save: \"true\"",
		"  shard:\n    needs: plan\n",
		"- if: ${{ vars.VTC_DEPS_CACHE != 'off' }}\n        uses: versatile-sh/vtc/action/deps-cache@",
		"cache: ${{ vars.VTC_DEPS_CACHE == 'off' }}",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("go-matrix.yml lacks %q", want)
		}
	}
	if got := strings.Count(workflow, "versatile-sh/vtc/action/deps-cache@"); got != 2 {
		t.Errorf("go-matrix.yml uses the deps cache action %d times, want the deps job and the shard", got)
	}
}

func TestADepsCacheHitNeitherDownloadsNorBuildsInTheSaveJob(t *testing.T) {
	action := read(t, "../action/deps-cache/action.yml")
	for _, want := range []string{
		"lookup-only: ${{ inputs.save == 'true' }}",
		"if: ${{ inputs.save == 'true' && steps.restore.outputs.cache-hit != 'true' && inputs.build != '' }}",
	} {
		if !strings.Contains(action, want) {
			t.Errorf("action.yml lacks %q", want)
		}
	}
}

func TestTheDepsCacheRestoresResultsAndDependenciesInOneStepWithRestoreKeys(t *testing.T) {
	restore := read(t, "../action/deps-cache/action.yml")
	for _, want := range []string{
		"restore_key=\"$key-results-$RESULTS-$SHA\"",
		"restore_keys=\"$key-results-$RESULTS-\"",
		"restore_keys=\"$restore_keys$ns-${digest%-*}-\"",
		"key: ${{ steps.key.outputs.restore-key }}",
		"restore-keys: ${{ steps.key.outputs.restore-keys }}",
		"ns=\"$RUNNER_OS-$RUNNER_ARCH-${ImageOS:-any}${SALT:+-$SALT}\"",
	} {
		if !strings.Contains(restore, want) {
			t.Errorf("deps-cache/action.yml lacks %q", want)
		}
	}
	if !regexp.MustCompile(`actions/cache/restore@[0-9a-f]{40}\b`).MatchString(restore) {
		t.Error("deps-cache/action.yml does not pin actions/cache/restore to a commit")
	}
	if got := strings.Count(restore, "actions/cache/restore@"); got != 1 {
		t.Errorf("deps-cache restores %d times, want one step for the dependencies and the results", got)
	}
	save := read(t, "../action/deps-cache/save/action.yml")
	if !regexp.MustCompile(`actions/cache/save@[0-9a-f]{40}\b`).MatchString(save) {
		t.Error("deps-cache/save/action.yml does not pin actions/cache/save to a commit")
	}
	for _, want := range []string{
		"key: ${{ inputs.key }}",
	} {
		if !strings.Contains(save, want) {
			t.Errorf("deps-cache/save/action.yml lacks %q", want)
		}
	}
}
