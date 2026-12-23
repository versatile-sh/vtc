"""Compares all that a Cypress project can see under vtc with what it sees under the plain command."""
import json
import os
import shutil
import subprocess
import sys

CONFIG = """{
  video: false,
  e2e: {
    supportFile: false,
    setupNodeEvents (on, config) {
      const keep = (name, value) => fs.writeFileSync(process.env.SEEN + '/' + name + '.json', JSON.stringify(value === undefined ? null : value))
      keep('setup', { config, own, cwd: process.cwd(), argv: process.argv.slice(2), env: process.env })
      on('task', { keep: ([name, value]) => keep(name, value) || null })
      on('before:run', (details) => keep('before-run', details))
      on('after:spec', (spec, results) => keep('after-spec', { spec, results }))
      on('after:run', (results) => keep('after-run', results))
      return { ...config, viewportWidth: 321 }
    },
  },
}
"""
SPEC = """const safely = (read) => {
  try {
    return read()
  } catch (error) {
    return String(error)
  }
}

it('sees the configuration of the project', () => {
  expect(Cypress.config('viewportWidth')).to.equal(321)
  cy.task('keep', ['test', {
    config: safely(() => Cypress.config()),
    env: safely(() => Cypress.env()),
    spec: safely(() => Cypress.spec),
    browser: safely(() => Cypress.browser),
    version: safely(() => Cypress.version),
    arch: safely(() => Cypress.arch),
    testingType: safely(() => Cypress.testingType),
  }])
})
"""
COMMON = "const fs = require('fs')\nconst own = __filename\nmodule.exports = " + CONFIG
MODULE = "import fs from 'node:fs'\nconst own = import.meta.url\nexport default " + CONFIG


def typed(own):
    return f"import fs from 'node:fs'\nimport {{ defineConfig }} from 'cypress'\nconst own: string = {own}\nexport default defineConfig({CONFIG})\n"


ALIASED = typed("__filename").replace("import { defineConfig } from 'cypress'\n", "import { defineConfig } from 'cypress'\nimport { width } from '@own/width'\n").replace("viewportWidth: 321", "viewportWidth: width")
WITH_PATHS = {"tsconfig.json": json.dumps({"compilerOptions": {"target": "ES2020", "module": "commonjs", "esModuleInterop": True, "baseUrl": ".", "paths": {"@own/*": ["own/*"]}}}),
              "own/width.ts": "export const width: number = 321\n"}
STARTER = {"tsconfig.json": json.dumps({"compilerOptions": {"target": "ES2022", "module": "ESNext", "moduleResolution": "bundler", "allowImportingTsExtensions": True,
                                                            "verbatimModuleSyntax": True, "noEmit": True, "strict": True, "skipLibCheck": True}})}
KINDS = [
    ("cypress.config.ts", ALIASED, "", "", WITH_PATHS),
    ("cypress.config.ts", typed("import.meta.url"), "module", "", STARTER),
    ("cypress.config.js", MODULE, "module", "", STARTER),
    ("cypress.config.js", COMMON, "", ""),
    ("cypress.config.js", MODULE, "module", ""),
    ("cypress.config.cjs", COMMON, "module", ""),
    ("cypress.config.mjs", MODULE, "", ""),
    ("cypress.config.ts", typed("__filename"), "", ""),
    ("cypress.config.ts", typed("import.meta.url"), "module", ""),
    ("cypress.config.cts", typed("__filename"), "module", ""),
    ("cypress.config.mts", typed("import.meta.url"), "", ""),
    ("ci/own.config.js", COMMON, "", "ci/own.config.js"),
    ("ci/own.config.ts", typed("import.meta.url"), "module", "./ci/own.config.ts"),
]
REFUSED = "vtc: Cypress did not start with the configuration that vtc puts around"


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as out:
        out.write(text)


def leaves(value, at=""):
    if isinstance(value, dict) and value:
        return {k: v for key, one in value.items() for k, v in leaves(one, f"{at}.{key}" if at else key).items()}
    if isinstance(value, list) and value:
        return {k: v for i, one in enumerate(value) for k, v in leaves(one, f"{at}[{i}]").items()}
    return {at: value}


def look(root, argvs):
    folder = os.path.join(root, "seen")
    shutil.rmtree(folder, ignore_errors=True)
    os.makedirs(folder)
    text = ""
    for argv in argvs:
        try:
            ran = subprocess.run(["timeout", "-k", "5", "90", *argv], cwd=root, env={**os.environ, "SEEN": folder}, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=120)
        except subprocess.TimeoutExpired as late:
            return None, text + (late.stdout or b"").decode() + f"\n{argv} does not end"
        text += ran.stdout
        if ran.returncode:
            return None, text
    told = {}
    for name in sorted(os.listdir(folder)):
        with open(os.path.join(folder, name)) as f:
            told[name.removesuffix(".json")] = json.load(f)
    return leaves(told), text


def of_vtc(vtc, root):
    told, text = look(root, [[vtc, "spec", "plan", "e2e", "--shards", "1"], [vtc, "spec", "test", "--shard", "0"]])
    log = os.path.join(root, ".vtc", "spec", "0", "log.txt")
    if os.path.exists(log):
        with open(log) as f:
            text += f.read()
    return told, text


def main():
    before, after, installed, version, out = sys.argv[1:]
    lines = [f"## Cypress {version}", "", "| File | `package.json` | In a test: plain, before, after | In `setupNodeEvents`: plain, before, after | Started without the file of vtc: before, after |", "|---|---|---|---|---|"]
    notes, wrong = [], []
    for i, (file, body, kind, given, *more) in enumerate(KINDS):
        root = os.path.join(out, f"{version}-{i}")
        shutil.rmtree(root, ignore_errors=True)
        os.makedirs(root)
        root = os.path.realpath(root)
        args = ["--config-file", given] if given else []
        write(os.path.join(root, file), body)
        write(os.path.join(root, "package.json"), json.dumps({"private": True, **({"type": kind.split(",")[0]} if kind else {})}))
        write(os.path.join(root, "cypress/e2e/sees.cy.js"), SPEC)
        for name, text in (more[0] if more else {}).items():
            write(os.path.join(root, name), text)
        kind += ", tsconfig.json with paths" if "own/width.ts" in (more[0] if more else {}) else ", tsconfig.json" if more else ""
        write(os.path.join(root, "vtc.yml"), "version: 1\ngates:\n  check:\n    steps:\n      - " + json.dumps(
            {"id": "e2e", "run": " ".join(["npx", "cypress", "run", *args]), "split": {"by": "cypress", "shards": 1, "args": args}}) + "\n")
        os.symlink(installed, os.path.join(root, "node_modules"))
        label = f"`{given or file}`"
        plain, said = look(root, [["npx", "cypress", "run", *args]])
        if plain is None:
            lines.append(f"| {label} | {kind} | the plain command fails | | |")
            sys.stdout.write(lines[-1] + "\n")
            sys.stdout.flush()
            notes.append(f"### {file} {kind}: the plain command fails\n\n```text\n{said[-1500:]}\n```\n")
            continue
        again, _ = look(root, [["npx", "cypress", "run", *args]])
        seen = {"plain": plain}
        refused = {}
        for name, vtc in (("before", before), ("after", after)):
            seen[name], said = of_vtc(vtc, root)
            refused[name] = REFUSED in said
            if seen[name] is None:
                notes.append(f"### {file} {kind}: vtc {name} fails\n\n```text\n{said[-3000:]}\n```\n")
        short = lambda v: "nothing" if v is None else "`" + str(v).replace(root, "PROJECT") + "`"
        cells = [", ".join(short((seen[n] or {}).get(key)) for n in ("plain", "before", "after")) for key in ("test.config.configFile", "setup.config.configFile")]
        lines.append(f"| {label} | {kind} | {cells[0]} | {cells[1]} | {'yes' if refused['before'] else 'no'}, {'yes' if refused['after'] else 'no'} |")
        steady = {k for k in plain if again and again.get(k) == plain[k]} | {k for k in seen["after"] or {} if k not in plain and k not in (again or {})}
        odd = sorted(k for k in steady if (seen["after"] or {}).get(k) != plain.get(k))
        notes.append(f"### {file} {kind}: {len(steady)} values compared, {len(odd)} differ between plain and after\n\n```text\n" + "\n".join(f"{k}: {short(plain.get(k))[:200]} -> {short((seen['after'] or {}).get(k))[:200]}" for k in odd) + "\n```\n")
        for key in ("test.config.configFile", "setup.config.configFile", "before-run.config.configFile", "after-run.config.configFile"):
            if (seen["after"] or {}).get(key) != plain.get(key):
                wrong.append(f"{file} {kind}: {key}")
        if refused["after"]:
            wrong.append(f"{file} {kind}: Cypress refuses the file of vtc")
        sys.stdout.write(lines[-1] + "\n")
        sys.stdout.flush()
    text = "\n".join(lines) + "\n\n" + "\n".join(notes)
    write(os.path.join(out, f"seen-{version}.md"), text)
    sys.stdout.write("\n" + text)
    if wrong:
        sys.exit("wrong: " + "; ".join(wrong))


if __name__ == "__main__":
    main()
