package jest

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

var (
	globalDropped = []string{
		"json", "outputFile", "shard", "testSequencer", "reporters", "maxWorkers", "maxConcurrency", "workerIdleMemoryLimit", "rootDir", "nonFlagArgs",
		"testPathPatterns", "testPathPattern", "listTests", "runTestsByPath", "passWithNoTests", "silent", "verbose", "notify", "notifyMode", "useStderr",
		"seed", "showSeed", "cacheDirectory", "projects", "watchman", "watchPlugins", "expand", "coverageDirectory", "coverageReporters", "coverageThreshold",
		"collectCoverageFrom", "coverageProvider", "skipFilter", "changedFilesWithAncestor", "bail", "noStackTrace", "forceExit",
	}
	globalRefused = map[string]string{
		"collectCoverage": "the run collects coverage", "watch": "the run watches", "watchAll": "the run watches", "onlyFailures": "the run selects by history",
		"onlyChanged": "the run selects by history", "lastCommit": "the run selects by history", "changedSince": "the run selects by history",
		"findRelatedTests": "the run selects by history", "filter": "a filter chooses the tests", "detectOpenHandles": "the run looks for open handles",
		"detectLeaks": "the run looks for leaks", "logHeapUsage": "the run logs the heap", "randomize": "the tests run in a random order",
		"testResultsProcessor": "a testResultsProcessor reads the results", "globalSetup": "a globalSetup runs once for all files",
		"globalTeardown": "a globalTeardown runs once for all files",
	}
	plainReporters = []string{"default", "agent", "summary", "verbose", "silent", "github-actions"}
)

func globalDigest(root string, raw json.RawMessage, whole bool) (string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return "", fmt.Errorf("%w: jest sent no global config", resultcache.ErrUncacheable)
	}
	for _, name := range slices.Sorted(maps.Keys(globalRefused)) {
		if v := string(top[name]); v != "" && v != "false" && v != "null" && v != `""` && v != "0" {
			return "", fmt.Errorf("%w: %s", resultcache.ErrUncacheable, globalRefused[name])
		}
	}
	var update string
	if err := json.Unmarshal(top["updateSnapshot"], &update); err != nil || update != "none" {
		return "", fmt.Errorf("%w: the run may write snapshots", resultcache.ErrUncacheable)
	}
	var reporters [][]json.RawMessage
	if v, ok := top["reporters"]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &reporters); err != nil {
			return "", fmt.Errorf("%w: jest reporters: %w", resultcache.ErrUncacheable, err)
		}
	}
	for _, r := range reporters {
		var name string
		if len(r) == 0 || json.Unmarshal(r[0], &name) != nil || (!whole && !slices.Contains(plainReporters, name)) {
			return "", fmt.Errorf("%w: the reporter %s would miss the files that did not run", resultcache.ErrUncacheable, name)
		}
	}
	for _, name := range globalDropped {
		delete(top, name)
	}
	canon, err := json.Marshal(top)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(canon), jsonString(root), "<rootDir>"), nil
}

func (p Project) refused() string {
	switch {
	case p.GlobalSetup != "" || p.GlobalTeardown != "":
		return "a globalSetup or globalTeardown runs once for all files"
	case p.Runner != "" && !slices.Contains(strings.Split(filepath.ToSlash(p.Runner), "/"), "jest-runner"):
		return "a custom runner decides how the tests run"
	}
	return ""
}
