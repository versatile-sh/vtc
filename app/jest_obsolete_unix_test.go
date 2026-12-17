//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const cleanSnapshot = "// Jest Snapshot v1, https://jestjs.io/docs/snapshot-testing\n\nexports[`snap 1`] = `1`;\n"

func TestAnObsoleteSnapshotFailsEveryRunAsInJest(t *testing.T) {
	env, dir := passingJestProject(t)
	writeJestFile(t, dir, "tests/snap.test.js", "test('snap', () => {\n  expect(1).toMatchSnapshot()\n})\n")
	writeJestFile(t, dir, "tests/__snapshots__/snap.test.js.snap", cleanSnapshot+"\nexports[`gone 1`] = `1`;\n")
	wantJestRuns(t, env, "an obsolete entry", app.ExitFail, 3)
}

func TestASnapshotFileNoTestOwnsFailsEveryRunAsInJest(t *testing.T) {
	env, dir := passingJestProject(t)
	for _, name := range []string{"mixed", "slow", "text", "tiny"} {
		if err := os.Remove(filepath.Join(dir, "tests", name+".test.js")); err != nil {
			t.Fatal(err)
		}
	}
	wantJestRuns(t, env, "clean snapshots", app.ExitOK, 2)
	writeJestFile(t, dir, "tests/__snapshots__/none.test.js.snap", cleanSnapshot)
	wantJestRuns(t, env, "a snapshot file no test owns", app.ExitFail, 2)
}
