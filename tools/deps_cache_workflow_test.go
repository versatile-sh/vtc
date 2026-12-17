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

func TestTheGoMatrixExampleSharesTheResultsOfAllShardsOnlyWhenAsked(t *testing.T) {
	workflow := read(t, "../examples/workflows/go-matrix.yml")
	_, shard, _ := strings.Cut(workflow, "\n  shard:\n")
	shard, check, ok := strings.Cut(shard, "\n  check:\n")
	if !ok {
		t.Fatal("go-matrix.yml has no shard and check job")
	}
	if !strings.Contains(workflow, "RESULTS: ${{ vars.VTC_SHARED_RESULTS == 'on' && '--results .vtc/results.bin' || '' }}\n") {
		t.Error("sharing results is not off unless the repository variable VTC_SHARED_RESULTS is on")
	}
	const prefix = "key: vtc-results-${{ env.TASK }}-${{ runner.os }}-${{ runner.arch }}-"
	for job, text := range map[string]string{"shard": shard, "check": check} {
		if !strings.Contains(text, " $RESULTS --junit") || !strings.Contains(text, "- if: ${{ vars.VTC_SHARED_RESULTS == 'on' }}\n        uses: actions/cache/restore@") || !strings.Contains(text, "restore-"+strings.Replace(prefix, "key:", "keys:", 1)+"\n") {
			t.Errorf("the %s job does not restore and use the joined results", job)
		}
	}
	if strings.Contains(shard, "actions/cache/save") || strings.Count(check, prefix) != 2 || strings.Count(check, "path: .vtc/results.bin") != 2 {
		t.Error("the check job alone saves the joined results, under the key the shards look for")
	}
}
