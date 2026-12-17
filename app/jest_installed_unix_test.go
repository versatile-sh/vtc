//go:build unix

package app_test

import (
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func TestAPackageEditedByHandRunsItsJestFilesAgain(t *testing.T) {
	env, dir := passingJestProject(t)
	writeJestFile(t, dir, "node_modules/dep/index.js", "module.exports = 1\n")
	writeJestFile(t, dir, "tests/dep.test.js", "test('dep', () => {\n  expect(require('dep')).toBe(1)\n})\n")
	wantJestRuns(t, env, "the package as it was installed", app.ExitOK, 2)
	writeJestFile(t, dir, "node_modules/dep/index.js", "module.exports = 2\n")
	wantJestRuns(t, env, "the package edited", app.ExitFail, 2)
}
