# docs/site

The site of vtc (https://vtc.versatile.sh): a landing page and the docs, prerendered to files. Fumadocs on React Router, Bun.

vtc is a test coordinator. It splits a test suite into parts that end together and proves that no test was lost.

## Commands

From the repository root, `mise run site` installs with the frozen lockfile, checks types, runs the tests and builds. In this folder:

```sh
bun run dev        # http://localhost:3013, with reload
bun run typecheck
bun run test
bun run build      # build/client: pages, search index, sitemap, llms.txt, .br and .gz, then the check of what search engines read
bun start          # serves build/client on $PORT, 3000 by default
```

The image is built from the repository root: `docker build -f docs/site/Dockerfile .`

## Folders

| Folder | Holds |
| --- | --- |
| `app/` | Routes, components and the landing page (`app/home/`) |
| `app/kit/` | Copy of the UI kit; do not edit, the tests verify it |
| `content/docs/` | One page per file, listed in `meta.json`; front matter needs `title`, `description` (110 to 160 characters, it opens the page) and `updated: "YYYY-MM-DD"`, the day its text changed; `seoTitle` is the title in search results |
| `scripts/` | `postbuild.ts` (Markdown twins, sitemap, robots.txt, llms.txt), `pack.ts` (compression) and `check-find.ts` (what search engines and assistants read) |
| `src/` | The server, `main.ts` and `files.ts`, which answers from disk; `family.ts` (the one sentence of every product) and `find.ts` (head, structured data, sitemap, robots.txt, llms.txt), with the same bytes in every site; `pages.ts`, which reads the docs; `guide.ts` (what `llms.txt` says of vtc) |
| `test/` | Tests |

The date of the landing page is `updated` in `app/lib/site.ts`.
