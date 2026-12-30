import { join, normalize } from "node:path";

/** The security headers of every answer. */
export const securityHeaders: Record<string, string> = {
  "x-content-type-options": "nosniff",
  "referrer-policy": "strict-origin-when-cross-origin",
  "x-frame-options": "DENY",
};

const media = /\.(png|webp|avif|jpe?g|gif|svg|ico|woff2?)$/;
const textual = /(\.(html|css|js|mjs|json|map|svg|xml|txt|md|data|webmanifest)|(^|\/)[^./]+)$/;
const encodings = [
  ["br", ".br"],
  ["gzip", ".gz"],
] as const;

/** Whether a file of the build is text: the build packs it and the answer varies by `accept-encoding`. */
export const packable = (path: string): boolean => textual.test(path);

/** What an answer is made of, for a site that sets headers of its own. */
export type Served = { path: string; status: number; file?: Bun.BunFile; name?: string };

/** `shared: false` is for pages behind a sign-in: no shared cache may keep them. */
export type Options = {
  missing?: (path: string) => string;
  shared?: boolean;
  headers?: (served: Served) => Record<string, string> | Promise<Record<string, string>>;
};

function cacheHeaders({ path, status }: Served, shared: boolean): Record<string, string> {
  const asset = path.startsWith("/assets/");
  if (asset && status === 200) return { "cache-control": "public, max-age=31536000, immutable" };
  if (!shared) return { "cache-control": "no-cache" };
  const browser = status !== 200 ? "public, max-age=60" : media.test(path) ? "public, max-age=86400" : "public, max-age=300, must-revalidate";
  if (asset) return { "cache-control": browser };
  return { "cache-control": browser, "cloudflare-cdn-cache-control": status === 200 ? "public, max-age=86400, stale-while-revalidate=86400" : "public, max-age=60" };
}

function typeOf(path: string, name: string, file: Bun.BunFile): string {
  if (path.startsWith("/api/search")) return "application/json; charset=utf-8";
  return name.endsWith(".md") ? "text/markdown; charset=utf-8" : file.type;
}

function accepted(header: string | null): Set<string> {
  const names = (header ?? "").split(",").map((part) => part.trim().toLowerCase().split(/\s*;\s*/));
  return new Set(names.filter(([, q]) => !/^q=0(\.0*)?$/.test(q ?? "")).map(([name]) => name!));
}

/** Answers what every server answers before it looks for a file, or gives the address and its decoded path. */
export function read(req: Request): Response | { url: URL; path: string } {
  const url = new URL(req.url);
  let path: string;
  try {
    path = decodeURIComponent(url.pathname);
  } catch {
    return new Response("Bad request", { status: 400, headers: securityHeaders });
  }
  if (path.includes("\0")) return new Response("Bad request", { status: 400, headers: securityHeaders });
  if (path === "/up") return new Response("ok");
  if (req.method !== "GET" && req.method !== "HEAD") return new Response("Method not allowed", { status: 405, headers: securityHeaders });
  if (url.pathname.length > 1 && url.pathname.endsWith("/")) {
    const location = `${url.pathname.replace(/^\/+/, "/").replace(/\/+$/, "") || "/"}${url.search}`;
    return new Response(null, { status: 301, headers: { ...securityHeaders, location } });
  }
  return { url, path };
}

/** Serves the built site in `root` from disk, keeping nothing between requests. */
export function createFiles(root: string, { missing = () => "/__spa-fallback.html", shared = true, headers }: Options = {}) {
  async function reply(body: Bun.BunFile | string, served: Served, own: Record<string, string>): Promise<Response> {
    const all = { ...securityHeaders, ...cacheHeaders(served, shared), ...own, ...(await headers?.(served)) };
    return new Response(body, { status: served.status, headers: all });
  }

  async function send(req: Request, path: string, name: string, status: number): Promise<Response | null> {
    const full = normalize(join(root, name));
    if (!full.startsWith(`${root}/`) || /\.(br|gz)$/.test(full)) return null;
    const file = Bun.file(full);
    if (!(await file.exists())) return null;
    const own: Record<string, string> = { "content-type": typeOf(path, full, file) };
    let body = file;
    if (packable(full)) {
      own.vary = "accept-encoding";
      const takes = accepted(req.headers.get("accept-encoding"));
      for (const [encoding, extension] of encodings) {
        if (!takes.has(encoding)) continue;
        const packed = Bun.file(`${full}${extension}`);
        if (!(await packed.exists())) continue;
        body = packed;
        own["content-encoding"] = encoding;
        own["content-disposition"] = "inline";
        break;
      }
    }
    return reply(body, { path, status, file, name: full }, own);
  }

  return async function answer(req: Request, path: string): Promise<Response> {
    const plain = { "content-type": "text/plain; charset=utf-8" };
    const found = await send(req, path, path, 200);
    if (found) return found;
    if (path.startsWith("/assets/")) return reply("Not found", { path, status: 404 }, { ...plain, "cache-control": "no-store" });
    return (await send(req, path, `${path}/index.html`, 200)) ?? (await send(req, path, missing(path), 404)) ?? reply("Not found", { path, status: 404 }, plain);
  };
}
