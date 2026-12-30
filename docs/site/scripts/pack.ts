import { join } from "node:path";
import { promisify } from "node:util";
import { brotliCompress, constants, gzip } from "node:zlib";
import { packable } from "../src/files";

const out = join(import.meta.dir, "../build/client");
const brotli = promisify(brotliCompress);
const zip = promisify(gzip);
const least = 1024;

const names = [...new Bun.Glob("**/*").scanSync({ cwd: out, dot: true })].filter(packable);
const sizes = await Promise.all(
  names.map(async (name) => {
    const file = join(out, name);
    const raw = await Bun.file(file).bytes();
    if (raw.length < least) return null;
    const [br, gz] = await Promise.all([brotli(raw, { params: { [constants.BROTLI_PARAM_QUALITY]: constants.BROTLI_MAX_QUALITY } }), zip(raw, { level: 9 })]);
    await Promise.all([Bun.write(`${file}.br`, br), Bun.write(`${file}.gz`, gz)]);
    return [raw.length, br.length, gz.length] as const;
  }),
);

const packed = sizes.filter((size) => size !== null);
const total = (at: 0 | 1 | 2) => `${Math.round(packed.reduce((sum, size) => sum + size[at], 0) / 1024)} kB`;
console.log(`pack: ${packed.length} files, ${total(0)} raw, ${total(1)} br, ${total(2)} gzip`);
