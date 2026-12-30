import { globSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

/** One page of the docs, as it stands in content/docs. */
export type Page = { url: string; title: string; description: string; updated: string; body: string };

/** One part of the menu of the docs with its pages. */
export type Section = { title: string; pages: Page[] };

const folder = 'content/docs';
const urlOf = (file: string) => `/docs/${file.replace(/(\.pt)?\.mdx?$/, '').replace(/(^|\/)index$/, '')}`.replace(/\/$/, '');
const filesOf = (root: string) => globSync('**/*.{md,mdx}', { cwd: join(root, folder) }).sort();

/** Every address of the docs, without the language. */
export function docsPaths(root: string): string[] {
  return [...new Set(filesOf(root).map(urlOf))].sort();
}

function readPage(root: string, file: string): Page {
  const [, head = '', body = ''] = /^---\n([\s\S]*?)\n---\n([\s\S]*)$/.exec(readFileSync(join(root, folder, file), 'utf8')) ?? [];
  const fields = new Map([...head.matchAll(/^(\w+): (.+)$/gm)].map(([, key = '', value = '']) => [key, value.startsWith('"') ? (JSON.parse(value) as string) : value]));
  const field = (name: string) => {
    const value = fields.get(name);
    if (!value) throw new Error(`${folder}/${file}: no ${name} in its front matter`);
    return value;
  };
  return { url: urlOf(file), title: field('title'), description: field('description'), updated: field('updated'), body: body.trim() };
}

/** The English pages in the order and the parts of the menu; fails when meta.json and the folder disagree. */
export function readSections(root: string): Section[] {
  const { pages: order } = JSON.parse(readFileSync(join(root, folder, 'meta.json'), 'utf8')) as { pages: string[] };
  const files = new Map(filesOf(root).flatMap((file) => (/\.pt\.mdx?$/.test(file) ? [] : [[file.replace(/\.mdx?$/, ''), file] as const])));
  const parts = order.some((name) => name.startsWith('---'));
  const sections = order.reduce<Section[]>((all, name) => {
    if (name.startsWith('---')) return [...all, { title: name.replaceAll('---', ''), pages: [] }];
    const file = files.get(name);
    if (!file) throw new Error(`${folder}/meta.json names ${name}, which is no page`);
    files.delete(name);
    const known = all.length ? all : [{ title: parts ? 'Start' : 'Docs', pages: [] }];
    known.at(-1)!.pages.push(readPage(root, file));
    return known;
  }, []);
  if (files.size) throw new Error(`${folder}/meta.json lacks ${[...files.keys()].join(', ')}`);
  return sections;
}

/** The English pages in the order of the menu. */
export const readPages = (root: string): Page[] => readSections(root).flatMap(({ pages }) => pages);

/** A page as one Markdown text: its title, the sentence that answers it, and the rest. */
export const markdown = ({ title, description, body }: Page) => `# ${title}\n\n> ${description}\n\n${body}\n`;
