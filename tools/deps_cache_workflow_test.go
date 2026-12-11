package tools_test

import (
	"strings"
	"testing"
)

func TestTheGoMatrixExampleWarmsAndRestoresTheDependenciesUnlessOptedOut(t *testing.T) {
	workflow := read(t, "../examples/workflows/go-matrix.yml")
	for _, want := range []string{
		"  deps:\n    if: ${{ vars.VTC_DEPS_CACHE != 'off' }}",
		"save: \"true\"",
		"needs: [plan, deps]",
		"if: ${{ !cancelled() && needs.plan.result == 'success' && needs.deps.result != 'failure' }}",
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

func TestTheResultsCacheExtendsTheDepsKeyAndFallsBackToItsNewestEarlierEntry(t *testing.T) {
	restore := read(t, "../action/results-cache/action.yml")
	for _, want := range []string{
		"prefix=\"$DEPS_KEY-results-$SCOPE-\"",
		"echo \"key=$prefix$SHA\"",
		"${{ steps.key.outputs.prefix }}\n          ${{ inputs.deps-key }}",
		"actions/cache/restore@0057852bfaa89a56745cba8c7296529d2fc39830",
	} {
		if !strings.Contains(restore, want) {
			t.Errorf("results-cache/action.yml lacks %q", want)
		}
	}
	save := read(t, "../action/results-cache/save/action.yml")
	for _, want := range []string{
		"actions/cache/save@0057852bfaa89a56745cba8c7296529d2fc39830",
		"key: ${{ inputs.key }}",
	} {
		if !strings.Contains(save, want) {
			t.Errorf("results-cache/save/action.yml lacks %q", want)
		}
	}
}
