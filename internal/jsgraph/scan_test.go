package jsgraph

import (
	"slices"
	"testing"
)

func specs(s scanned) []string {
	out := make([]string, 0, len(s.Refs))
	for _, r := range s.Refs {
		out = append(out, r.Spec)
	}
	slices.Sort(out)
	return out
}

func TestScanFindsEveryLiteralSpecifier(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
		opaque    bool
	}{
		{"default import", `import a from "./a"`, []string{"./a"}, false},
		{"named and namespace", "import a, { b as c } from './a'\nimport * as ns from './n'", []string{"./a", "./n"}, false},
		{"side effect", `import './polyfill'`, []string{"./polyfill"}, false},
		{"type only", `import type { T } from './t'`, []string{"./t"}, false},
		{"export from", "export * from './x'\nexport { y } from './y'\nexport * as z from './z'", []string{"./x", "./y", "./z"}, false},
		{"export declaration is not an edge", "export const from = 'x'\nexport function f() {}", []string{}, false},
		{"import named from", `import from from "./f"`, []string{"./f"}, false},
		{"require", `const a = require('./a'); const { b } = require("b")`, []string{"./a", "b"}, false},
		{"require.resolve", `require.resolve('./r')`, []string{"./r"}, false},
		{"spread require", `module.exports = { ...require('./base') }`, []string{"./base"}, false},
		{"ts import equals", `import fs = require('fs')`, []string{"fs"}, false},
		{"dynamic import", "const m = await import('./m')\nimport(`./t`)", []string{"./m", "./t"}, false},
		{"import.meta is not an edge", `const u = import.meta.url`, []string{}, false},
		{"jest mocks", "jest.mock('./a')\njest.requireActual('./b')\njest.doMock('./c', () => 1)", []string{"./a", "./b", "./c"}, false},
		{"method named require", `client.require('./x'); obj.import('./y')`, []string{}, false},
		{"reference path", "/// <reference path=\"./g.d.ts\" />\n/// <reference types='node' />", []string{"./g.d.ts", "node"}, false},
		{"line comment", "// import './a'\nimport './b'", []string{"./b"}, false},
		{"block comment", "/* require('./a') */ require('./b')", []string{"./b"}, false},
		{"strings hide imports", `const s = "import './a'"; const t = 'require("./b")'`, []string{}, false},
		{"template hides imports", "const s = `import './a'`\nimport './b'", []string{"./b"}, false},
		{"nested template", "const s = `${`${require('./a')}`}`\nimport './b'", []string{"./a", "./b"}, false},
		{"regex with quotes", "const r = /['\"]/g\nimport './a'", []string{"./a"}, false},
		{"regex with slash in class", "const r = /[/]'/\nimport './a'", []string{"./a"}, false},
		{"division is not a regex", "const x = a / b / require('./a')", []string{"./a"}, false},
		{"jsx apostrophe", "const v = <p>Don't</p>\nimport './a'", []string{"./a"}, false},
		{"hashbang", "#!/usr/bin/env node\nrequire('./a')", []string{"./a"}, false},
		{"byte order mark", "\xef\xbb\xbfimport './a'", []string{"./a"}, false},
		{"byte order mark before hashbang", "\xef\xbb\xbf#!/usr/bin/env node\nrequire('./a')", []string{"./a"}, false},
		{"non-literal require", `require(name)`, []string{}, true},
		{"require as a value", "const r = require\nr('./x')", []string{}, true},
		{"typeof require", "if (typeof require === 'function') {}", []string{}, true},
		{"module.require", "module.require('./x')", []string{}, true},
		{"createRequire", "const req = createRequire(import.meta.url)\nreq('./x')", []string{}, true},
		{"require.context", "require.context('./pages', true)", []string{}, true},
		{"import.meta.glob", "const m = import.meta.glob('./pages/*.ts')", []string{}, true},
		{"import.meta.url is not opaque", "const u = new URL('./a', import.meta.url)", []string{}, false},
		{"require as a property key", "const o = { require: 1, x: 2 }", []string{}, false},
		{"concatenated require", `require('./a' + x)`, []string{}, true},
		{"template import with substitution", "import(`./p/${n}`)", []string{}, true},
		{"non-literal jest.mock", `jest.mock(path)`, []string{}, true},
		{"escaped specifier", "require('./\\u0061')", []string{}, true},
		{"jest mock with a type", "jest.mock<typeof X>('./a')\njest.requireActual<Map<string, () => A>>('./b')", []string{"./a", "./b"}, false},
		{"jest mocks in a chain", "jest.mock('./a').mock('./b', () => 1).dontMock('./c')", []string{"./a", "./b", "./c"}, false},
		{"jest imported", "import { jest, test } from '@jest/globals'\nconst { expect, jest } = require('@jest/globals')", []string{"@jest/globals", "@jest/globals"}, false},
		{"jest as a key", "module.exports = { env: { node: true, jest: true } }\nlet f: typeof jest", []string{}, false},
		{"jest method taken out", "const { requireActual } = jest\nrequireActual('./a')", []string{}, true},
		{"jest method as a value", "const actual = jest.requireActual\nactual('./a')", []string{}, true},
		{"jest by index", "jest['requireActual']('./a')", []string{}, true},
		{"jest renamed", "const { jest: j } = globals\nj.requireActual('./a')", []string{}, true},
		{"jest imported under another name", "import { jest as j } from 'g'\nj.requireActual('./a')", []string{"g"}, true},
		{"jest handed on", "helper(jest)", []string{}, true},
		{"jest handed on in an object", "helper({ jest })", []string{}, true},
		{"eval", "eval(\"require('./a')\")", []string{}, true},
		{"new Function", "new Function('r', \"return r('./a')\")", []string{}, true},
		{"a type named Function", "const f: Function = g", []string{}, false},
		{"require.main.require", "require.main.require('./a')", []string{}, true},
		{"Module._load", "Module._load('./a')", []string{}, true},
		{"unterminated block comment", "/* x\nimport './a'", []string{}, true},
		{"unterminated template", "const s = `x\nimport './a'", []string{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := scan(c.src)
			if s := specs(got); !slices.Equal(s, slices.Sorted(slices.Values(c.want))) {
				t.Fatalf("specs = %q, want %q", s, c.want)
			}
			if (got.Opaque != "") != c.opaque {
				t.Fatalf("opaque = %q, want %v", got.Opaque, c.opaque)
			}
		})
	}
}

func TestScanKinds(t *testing.T) {
	got := scan("import './s'\nimport('./d')\nrequire('./r')\njest.mock('./m')\n/// <reference path=\"./p\" />\n/// <reference types=\"t\" />")
	want := map[string]refKind{"./s": kindStatic, "./d": kindDynamic, "./r": kindRequire, "./m": kindMock, "./p": kindReference, "t": kindTypes}
	if len(got.Refs) != len(want) {
		t.Fatalf("refs = %v", got.Refs)
	}
	for _, r := range got.Refs {
		if want[r.Spec] != r.Kind {
			t.Errorf("%q kind = %d, want %d", r.Spec, r.Kind, want[r.Spec])
		}
	}
}
