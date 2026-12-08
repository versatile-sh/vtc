import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";

const root = resolve(process.argv[2] ?? "readmes");
if (!existsSync(root)) {
  console.error("usage: node diagram-audit.mjs [<readmes dir>]  (one folder per project, holding its diagram-*-dark.svg)");
  process.exit(2);
}
const kinds = new Map();
let total = 0;
for (const project of readdirSync(root)) {
  const dir = join(root, project);
  if (!existsSync(dir) || !readdirSync(dir).length) continue;
  for (const f of readdirSync(dir).filter((f) => /^diagram-.+-dark\.svg$/.test(f))) {
    const kind = readFileSync(join(dir, f), "utf8").match(/data-kind="([^"]+)"/)?.[1] ?? "untagged";
    kinds.set(kind, [...(kinds.get(kind) ?? []), `${project}/${f}`]);
    total++;
  }
}
for (const [kind, files] of [...kinds].sort((a, b) => b[1].length - a[1].length)) console.log(`${kind.padEnd(10)} ${files.length}`);
const [top, files] = [...kinds].sort((a, b) => b[1].length - a[1].length)[0] ?? [];
if (top && files.length > total / 2) {
  console.warn(`diagram-audit: warning: ${files.length} of ${total} diagrams are "${top}". README diagrams follow each system's real shape; check that these are not one template for all.`);
  process.exitCode = 1;
}
console.log(`diagram-audit: ${total} diagram(s), ${kinds.size} kind(s)`);
