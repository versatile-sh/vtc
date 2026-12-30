import { afterAll, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { brotliCompressSync, gzipSync } from "node:zlib";
import { createFiles, read } from "../src/files";

const top = mkdtempSync(join(tmpdir(), "files-"));
const root = join(top, "client");
mkdirSync(join(root, "docs"), { recursive: true });
mkdirSync(join(root, "assets"));
const page = "<!DOCTYPE html><title>page</title>".repeat(60);
writeFileSync(join(top, "outside.txt"), "outside");
writeFileSync(join(root, "docs/index.html"), page);
writeFileSync(join(root, "x.html"), page);
writeFileSync(join(root, "x.html.br"), brotliCompressSync(page));
writeFileSync(join(root, "x.html.gz"), gzipSync(page));
writeFileSync(join(root, "page.md"), "# page");
writeFileSync(join(root, "assets/app-1.js"), "run()");
writeFileSync(join(root, "__spa-fallback.html"), "<title>lost</title>");

const answer = createFiles(root);
const server = Bun.serve({
  port: 0,
  fetch(req) {
    const asked = read(req);
    return asked instanceof Response ? asked : answer(req, asked.path);
  },
});
const ask = (path: string, encoding = "identity", method = "GET") =>
  fetch(`${server.url.origin}${path}`, { method, redirect: "manual", decompress: false, headers: { "accept-encoding": encoding } } as RequestInit);

afterAll(() => {
  server.stop(true);
  rmSync(top, { recursive: true });
});

test("brotli is chosen before gzip", async () => {
  const got = await ask("/x.html", "gzip, br");
  expect(got.headers.get("content-encoding")).toBe("br");
  expect(got.headers.get("content-type")).toStartWith("text/html");
  expect(got.headers.get("vary")).toBe("accept-encoding");
  expect(got.headers.get("content-disposition")).toBe("inline");
  expect((await got.bytes()).length).toBe(brotliCompressSync(page).length);
});

test("gzip is chosen when brotli is not accepted", async () => {
  for (const encoding of ["gzip", "br;q=0, gzip"]) expect((await ask("/x.html", encoding)).headers.get("content-encoding")).toBe("gzip");
});

test("the file is sent as it is when neither is accepted", async () => {
  const got = await ask("/x.html");
  expect(got.headers.get("content-encoding")).toBeNull();
  expect(await got.text()).toBe(page);
});

test("HEAD answers the headers and no body", async () => {
  const got = await ask("/x.html", "br", "HEAD");
  expect([got.status, got.headers.get("content-encoding"), await got.text()]).toEqual([200, "br", ""]);
});

test("a folder answers its index, Markdown and the search keep their types", async () => {
  expect(await (await ask("/docs")).text()).toBe(page);
  expect((await ask("/page.md")).headers.get("content-type")).toStartWith("text/markdown");
});

test("an unknown page answers the missing page for a minute", async () => {
  const got = await ask("/nope.png");
  expect([got.status, got.headers.get("cache-control"), await got.text()]).toEqual([404, "public, max-age=60", "<title>lost</title>"]);
});

test("assets are kept a year, and a missing one is not kept", async () => {
  expect((await ask("/assets/app-1.js")).headers.get("cache-control")).toBe("public, max-age=31536000, immutable");
  const got = await ask("/assets/gone.js");
  expect([got.status, got.headers.get("cache-control"), await got.text()]).toEqual([404, "no-store", "Not found"]);
});

test("pages behind a sign-in are never kept by a shared cache", async () => {
  const got = await createFiles(root, { shared: false })(new Request("http://site/x.html"), "/x.html");
  expect([got.headers.get("cache-control"), got.headers.get("cloudflare-cdn-cache-control")]).toEqual(["no-cache", null]);
});

test("a packed file is not an address of its own", async () => {
  for (const path of ["/x.html.br", "/x.html.gz", "/x.html%2ebr"]) expect((await ask(path, "br")).status).toBe(404);
});

test("no address climbs out of the build", async () => {
  for (const path of ["/../outside.txt", "/%2e%2e/outside.txt", "/..%2foutside.txt", "/docs/..%2f..%2foutside.txt"]) {
    const got = await answer(new Request("http://site/"), decodeURIComponent(path));
    expect([path, got.status]).toEqual([path, 404]);
    expect([path, (await ask(path)).status]).toEqual([path, 404]);
  }
});

test("a broken escape or a null byte is refused", async () => {
  for (const path of ["/%E0%A4%A", "/%", "/x%00.html"]) expect([path, (await ask(path)).status]).toEqual([path, 400]);
});

test("a trailing slash moves, and never to another host", async () => {
  const got = await ask("//elsewhere.test/");
  expect([got.status, got.headers.get("location")]).toEqual([301, "/elsewhere.test"]);
});

test("only GET and HEAD are answered", async () => {
  expect((await ask("/x.html", "br", "POST")).status).toBe(405);
});
