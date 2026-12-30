import { join } from "node:path";
import { site } from "../app/lib/site";
import { createFiles, read } from "./files";
import { twinHeaders } from "./find";

const answer = createFiles(join(import.meta.dir, "../build/client"), { headers: twinHeaders(site.url) });

/** Answers one request with a file of the build, or the page not found. */
export async function handle(req: Request): Promise<Response> {
  const asked = read(req);
  return asked instanceof Response ? asked : answer(req, asked.path);
}

if (import.meta.main) {
  const server = Bun.serve({ port: Number(process.env.PORT || 3000), fetch: handle });
  console.log(`vtc site on :${server.port}`);
}
