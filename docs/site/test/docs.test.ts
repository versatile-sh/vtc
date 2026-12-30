import { expect, test } from 'bun:test';
import { globSync, readFileSync } from 'node:fs';
import { docsSeo, homeSeo } from '../app/lib/seo';
import { site } from '../app/lib/site';

const files = globSync('content/docs/*.md');
const pages = new Set(files.map((file) => `/docs/${file.slice('content/docs/'.length, -3)}`.replace(/\/index$/, '')));

test('every link to a page of the docs has a page', () => {
  for (const file of files) {
    for (const [, path] of readFileSync(file, 'utf8').matchAll(/\]\((\/docs[^)#]*)/g)) expect([file, pages.has(path!)]).toEqual([file, true]);
  }
});

test('a page of the docs names its English address as the original at both of its addresses, and its Markdown twin', () => {
  const tags = docsSeo({ path: '/docs/proof', title: 't', description: 'd', updated: '2026-12-29' });
  expect(tags).toContainEqual({ tagName: 'link', rel: 'canonical', href: 'https://vtc.versatile.sh/docs/proof' });
  expect(tags).toContainEqual({ tagName: 'link', rel: 'alternate', type: 'text/markdown', href: 'https://vtc.versatile.sh/docs/proof.md' });
  expect(tags).toContainEqual({ title: 't · vtc' });
  expect(tags.filter((tag) => 'hrefLang' in tag)).toEqual([]);
});

test('the home names both languages', () => {
  const tags = homeSeo('pt');
  expect(tags).toContainEqual({ tagName: 'link', rel: 'canonical', href: 'https://vtc.versatile.sh/pt' });
  expect(tags).toContainEqual({ tagName: 'link', rel: 'alternate', hrefLang: 'en', href: 'https://vtc.versatile.sh/' });
});

test('every install command is the one of the site, never @latest', () => {
  const sources = [...files, ...globSync('app/{home,lib,routes,components}/**/*.{ts,tsx}'), 'scripts/postbuild.ts', 'src/guide.ts', '../../README.md'];
  for (const file of sources) {
    const text = readFileSync(file, 'utf8');
    expect([file, text.includes('@latest')]).toEqual([file, false]);
    for (const [command] of text.matchAll(/go install github\.com\/versatile-sh\/vtc\/cmd\/vtc@(?!<)[\w.-]+/g)) expect([file, command]).toEqual([file, site.install]);
  }
});
