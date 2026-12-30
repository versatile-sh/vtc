import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { site } from '../app/lib/site';
import { languagesOf, llmsFull, llmsTxt, robotsTxt, sitemapXml } from '../src/find';
import { guide } from '../src/guide';
import { markdown, readSections } from '../src/pages';

const root = join(import.meta.dir, '..');
const out = join(root, 'build/client');
const sections = readSections(root);
const pages = sections.flatMap((section) => section.pages);

for (const page of pages) {
  const file = join(out, `${page.url}.md`);
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, markdown(page));
}

const languages = languagesOf((tongue) => (tongue === 'en' ? `${site.url}/` : `${site.url}/pt`));
const entries = [
  { url: languages.en!, updated: site.updated, languages },
  { url: languages['pt-BR']!, updated: site.updated, languages },
  ...pages.map(({ url, updated }) => ({ url: `${site.url}${url}`, updated })),
];
const listed = sections.map(({ title, pages: own }) => ({ title, pages: own.map((page) => ({ title: page.title, url: `${site.url}${page.url}.md`, about: page.description })) }));

writeFileSync(join(out, 'sitemap.xml'), sitemapXml(entries));
writeFileSync(join(out, 'robots.txt'), robotsTxt(site.url));
writeFileSync(join(out, 'llms.txt'), llmsTxt({ ...guide, sections: listed }));
writeFileSync(join(out, 'llms-full.txt'), llmsFull(pages.map((page) => ({ url: `${site.url}${page.url}`, text: markdown(page) }))));
console.log(`postbuild: ${pages.length} Markdown pages, sitemap.xml (${entries.length} addresses), robots.txt, llms.txt, llms-full.txt`);
