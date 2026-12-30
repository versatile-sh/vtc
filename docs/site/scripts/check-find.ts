import { existsSync, globSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { family, organization } from '../src/family';

type Json = Record<string, unknown>;
type Heading = { level: number; text: string };
type Page = {
  path: string;
  lang: string;
  titles: string[];
  metas: Map<string, string>;
  canonicals: string[];
  languages: Map<string, string>;
  twin?: string;
  graphs: string[];
  headings: Heading[];
  ids: Set<string>;
  links: string[];
  silent: string[];
  text: string;
};

const built = join(import.meta.dir, '../build/client');
const out = process.argv[2] ?? built;
const longestTitle = 60;
const shortest = 110;
const longest = 160;
const together = ['Works well with', 'Funciona bem com'];
const readers = ['*', 'Googlebot', 'Bingbot', 'GPTBot', 'OAI-SearchBot', 'ChatGPT-User', 'ClaudeBot', 'Claude-SearchBot', 'Claude-User', 'PerplexityBot', 'Perplexity-User', 'Google-Extended'];
const letters: Record<string, string> = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };

const problems = new Map<string, string[]>();
const fail = (rule: string, where: string, what: string) => problems.set(rule, [...(problems.get(rule) ?? []), `${where}: ${what}`]);
const notes: string[] = [];

const decode = (text: string) =>
  text.replace(/&(?:#x([\da-f]+)|#(\d+)|([a-z]+));/gi, (all, hex?: string, number?: string, name?: string) =>
    hex ? String.fromCodePoint(Number.parseInt(hex, 16)) : number ? String.fromCodePoint(Number(number)) : (letters[name ?? ''] ?? all),
  );
const flat = (text: string) => decode(text).replace(/\s+/g, ' ').trim();
const sizeOf = (text: string) => [...text].length;
const read = (name: string) => (existsSync(join(out, name)) ? readFileSync(join(out, name), 'utf8') : '');
const isFile = (path: string) => existsSync(join(out, path)) && statSync(join(out, path)).isFile();

function readPage(file: string): Page {
  const path = file === 'index.html' ? '/' : `/${file.replace(/(\/index)?\.html$/, '')}`;
  const page: Page = { path, lang: '', titles: [], metas: new Map(), canonicals: [], languages: new Map(), graphs: [], headings: [], ids: new Set(), links: [], silent: [], text: '' };
  let covered = 0;
  const cover = {
    element(element: HTMLRewriterTypes.Element) {
      covered += 1;
      element.onEndTag(() => {
        covered -= 1;
      });
    },
  };
  new HTMLRewriter()
    .on('html', { element: (html) => void (page.lang = html.getAttribute('lang') ?? '') })
    .on('head > title', { element: () => void page.titles.push(''), text: (piece) => void (page.titles[page.titles.length - 1] += piece.text) })
    .on('meta', { element: (meta) => void page.metas.set(meta.getAttribute('name') ?? meta.getAttribute('property') ?? '', decode(meta.getAttribute('content') ?? '')) })
    .on('link', {
      element(link) {
        const href = decode(link.getAttribute('href') ?? '');
        const rel = link.getAttribute('rel');
        const tag = link.getAttribute('hreflang');
        if (rel === 'canonical') page.canonicals.push(href);
        if (rel === 'alternate' && tag) page.languages.set(tag, href);
        if (rel === 'alternate' && link.getAttribute('type') === 'text/markdown') page.twin = href;
      },
    })
    .on('script[type="application/ld+json"]', { element: () => void page.graphs.push(''), text: (piece) => void (page.graphs[page.graphs.length - 1] += piece.text) })
    .on('script, style, template, noscript, title', cover)
    .on('h1, h2, h3, h4, h5, h6', { element: (heading) => void page.headings.push({ level: Number(heading.tagName[1]), text: '' }), text: (piece) => void (page.headings[page.headings.length - 1]!.text += piece.text) })
    .on('[id]', { element: (element) => void page.ids.add(decode(element.getAttribute('id') ?? '')) })
    .on('a[href]', { element: (link) => void page.links.push(decode(link.getAttribute('href') ?? '')) })
    .on('img:not([alt])', { element: (picture) => void page.silent.push(picture.getAttribute('src') ?? '') })
    .onDocument({ text: (piece) => void (page.text += covered ? '' : piece.text) })
    .transform(readFileSync(join(out, file), 'utf8'));
  return { ...page, titles: page.titles.map(flat), headings: page.headings.map(({ level, text }) => ({ level, text: flat(text) })), text: flat(page.text) };
}

const files = globSync('**/*.html', { cwd: out }).sort();
if (!files.includes('index.html')) throw new Error(`${out} holds no built site`);
const isShell = (file: string) => file !== 'index.html' && !file.endsWith('/index.html');
const pages = new Map(files.filter((file) => !isShell(file)).map((file) => readPage(file)).map((page) => [page.path, page]));
const origin = new URL(pages.get('/')!.canonicals[0] ?? 'https://unknown.invalid').origin;
const product = family.find((one) => one.url === origin);
if (!product) throw new Error(`${origin} is not in src/family.ts`);

const pathOf = (url: string) => (url.startsWith(origin) ? decodeURIComponent(new URL(url).pathname) : url);
const plain = (path: string) => path.replace(/^\/pt(-br)?(?=\/|$)/, '') || '/';
const tongueOf = (page: Page) => (page.lang.startsWith('pt') ? 'pt' : 'en');
const isOwn = (page: Page) => pathOf(page.canonicals[0] ?? '') === page.path;
const isOpen = (page: Page) => !page.metas.get('robots')?.includes('noindex');
const isDocs = (page: Page) => /^\/docs(\/|$)/.test(plain(page.path));
const isPost = (page: Page) => /^\/blog\/./.test(plain(page.path));
const all = [...pages.values()];
const listed = all.filter((page) => isOwn(page) && isOpen(page));

for (const file of files.filter(isShell)) if (isOpen(readPage(file))) fail('page not found', file, 'is not noindex');

const sitemap = new Map<string, { updated: string; languages: Map<string, string> }>();
for (const [entry] of read('sitemap.xml').matchAll(/<url>[\s\S]*?<\/url>/g)) {
  const url = decode(/<loc>([^<]*)<\/loc>/.exec(entry)?.[1] ?? '');
  const languages = new Map([...entry.matchAll(/<xhtml:link\b[^>]*\bhreflang="([^"]*)"[^>]*\bhref="([^"]*)"/g)].map(([, tag, href]) => [tag!, decode(href!)]));
  if (sitemap.has(pathOf(url))) fail('sitemap', url, 'stands twice');
  if (url !== `${origin}${encodeURI(pathOf(url))}` || (pathOf(url) !== '/' && url.endsWith('/'))) fail('sitemap', url, 'is not a plain address of this site');
  sitemap.set(pathOf(url), { updated: /<lastmod>([^<]*)<\/lastmod>/.exec(entry)?.[1] ?? '', languages });
}

function checkHead(page: Page) {
  const { path, titles, metas, canonicals } = page;
  const canonical = canonicals[0] ?? '';
  const title = titles[0] ?? '';
  const description = metas.get('description') ?? '';
  if (titles.length !== 1 || !title) fail('title', path, `${titles.length} titles`);
  if (!description) fail('description', path, 'none');
  if (canonicals.length !== 1) fail('canonical', path, `${canonicals.length} canonical addresses`);
  else if (!isOwn(page)) {
    const original = pages.get(pathOf(canonical));
    if (!original || !isOwn(original) || !isOpen(original)) fail('canonical', path, `${canonical} is not a page that search engines may list`);
    if (!isOpen(page)) fail('canonical', path, 'is noindex and names another page as the original');
  }
  if (isOwn(page)) {
    if (canonical !== `${origin}${encodeURI(path)}`) fail('canonical', path, `${canonical} is not written as ${origin}${encodeURI(path)}`);
    if (sizeOf(title) > longestTitle) fail('title', path, `${sizeOf(title)} characters, at most ${longestTitle}: ${title}`);
    if (description && (sizeOf(description) < shortest || sizeOf(description) > longest)) fail('description', path, `${sizeOf(description)} characters, not ${shortest} to ${longest}: ${description}`);
    if (/[—]/.test(title + description)) fail('title', path, 'a long dash in the title or the description');
    const [width, height] = cardSize(metas.get('og:image') ?? '');
    if (width !== 1200 || height !== 630) fail('share card', path, `${metas.get('og:image') ?? 'no og:image'} is ${width ? `${width}x${height}` : 'no PNG of this site'}, not 1200x630`);
    for (const name of ['og:title', 'og:description', 'og:type', 'og:site_name', 'og:locale', 'og:image:alt']) if (!metas.get(name)) fail('share card', path, `no ${name}`);
    if (metas.get('og:url') !== canonical) fail('share card', path, `og:url ${metas.get('og:url') ?? 'is missing'} and the canonical address differ`);
    if (metas.get('twitter:card') !== 'summary_large_image') fail('share card', path, 'the X card is not summary_large_image');
  }
  if (isOwn(page) && isOpen(page) && !metas.get('robots')?.includes('max-image-preview:large')) fail('large preview', path, 'no max-image-preview:large');
}

function cardSize(url: string): [number, number] {
  const path = pathOf(url);
  if (!path.endsWith('.png') || !isFile(path)) return [0, 0];
  const head = readFileSync(join(out, path)).subarray(16, 24);
  return [head.readUInt32BE(0), head.readUInt32BE(4)];
}

function checkTwice(rule: string, textOf: (page: Page) => string) {
  const seen = new Map<string, string>();
  for (const page of listed) {
    const text = textOf(page);
    if (text && seen.has(text)) fail(rule, page.path, `the same as ${seen.get(text)}: ${text}`);
    else seen.set(text, page.path);
  }
}

function checkLanguages(page: Page) {
  const { path, languages } = page;
  if (!page.lang) fail('languages', path, 'the page names no language');
  if (!isOwn(page) || !isOpen(page)) {
    if (languages.size) fail('languages', path, 'names its languages although search engines do not list it');
    return;
  }
  const versions = listed.filter((other) => plain(other.path) === plain(path));
  if (versions.length < 2 && languages.size === 0) return;
  for (const other of versions) {
    const tag = [...languages].find(([name, url]) => name !== 'x-default' && pathOf(url) === other.path)?.[0];
    if (tag !== other.lang) fail('languages', path, `does not name ${other.path} as its ${other.lang} version`);
  }
  if (!languages.has('x-default')) fail('languages', path, 'no x-default');
  for (const [tag, url] of languages) {
    const other = pages.get(pathOf(url));
    if (!other || !listed.includes(other)) fail('languages', path, `${tag} leads to ${url}, which search engines may not list`);
    else if (!Bun.deepEquals(other.languages, languages)) fail('languages', path, `${other.path} does not answer with the same languages`);
  }
}

function checkText(page: Page) {
  const levels = page.headings.map(({ level }) => level);
  const first = levels.filter((level) => level === 1).length;
  if (first !== 1) fail('headings', page.path, `${first} h1`);
  else if (levels[0] !== 1) fail('headings', page.path, `an h${levels[0]} stands before the h1`);
  levels.forEach((level, index) => {
    if (index && level > levels[index - 1]! + 1) fail('headings', page.path, `h${level} after h${levels[index - 1]}: ${page.headings[index]!.text}`);
  });
  for (const source of page.silent) fail('pictures', page.path, `${source} has no alt`);
  if (isDocs(page) && !page.text.includes(flat(page.metas.get('description') ?? ''))) fail('answer first', page.path, 'does not show the sentence of its description');
}

function walk(value: unknown, visit: (node: Json) => void) {
  if (!value || typeof value !== 'object') return;
  if (!Array.isArray(value)) visit(value as Json);
  for (const inner of Object.values(value)) walk(inner, visit);
}

function checkGraph(page: Page) {
  const { path } = page;
  const wrong = (what: string) => fail('structured data', path, what);
  if (page.graphs.length !== 1) return wrong(`${page.graphs.length} blocks, not 1`);
  let data: Json;
  try {
    data = JSON.parse(page.graphs[0]!) as Json;
  } catch {
    return wrong('does not parse');
  }
  if (data['@context'] !== 'https://schema.org' || !Array.isArray(data['@graph'])) return wrong('is not one @graph of schema.org');
  const nodes: Json[] = [];
  walk(data['@graph'], (node) => nodes.push(node));
  const known = nodes.filter((node) => node['@type'] && node['@id']).map((node) => node['@id']);
  for (const node of nodes) if (!node['@type'] && node['@id'] && !known.includes(node['@id'])) wrong(`${String(node['@id'])} is named and nowhere described`);
  if (new Set(known).size !== known.length) wrong('describes one @id twice');
  for (const node of nodes) for (const word of ['aggregateRating', 'review', 'ratingValue']) if (word in node) wrong(`claims a ${word}`);

  const typed = (type: string) => (data['@graph'] as Json[]).find((node) => [node['@type']].flat().includes(type));
  const need = (type: string) => typed(type) ?? (wrong(`no ${type}`), {} as Json);
  if (!Bun.deepEquals(need('Organization'), { ...organization })) wrong('Organization is not the one of src/family.ts');
  need('WebSite');
  if (plain(path) === '/') {
    const tool = need('SoftwareApplication');
    const { price } = (tool.offers ?? {}) as Json;
    if (tool.applicationCategory !== 'DeveloperApplication' || price !== '0' || !tool.license || !tool.operatingSystem) wrong('SoftwareApplication lacks its category, price 0, licence or systems');
    if (!String(tool.codeRepository).startsWith('https://github.com/versatile-sh/')) wrong('SoftwareApplication has no codeRepository');
    if ((tool.publisher as Json | undefined)?.['@id'] !== organization['@id']) wrong('SoftwareApplication does not name Versatile as its publisher');
    if (tool.description !== product!.sentence[tongueOf(page)]) wrong('SoftwareApplication is not described by the one sentence');
  }
  if (isDocs(page) || isPost(page)) {
    const text = need(isDocs(page) ? 'TechArticle' : 'BlogPosting');
    const updated = sitemap.get(pathOf(page.canonicals[0] ?? ''))?.updated;
    if (!/^\d{4}-\d{2}-\d{2}/.test(String(text.dateModified))) wrong('no dateModified');
    else if (updated && updated !== text.dateModified) wrong(`dateModified ${String(text.dateModified)} is not the ${updated} of the sitemap`);
    if (text.url !== page.canonicals[0]) wrong('the text does not name the canonical address');
    if (text.headline !== page.headings.find(({ level }) => level === 1)?.text) wrong(`the headline "${String(text.headline)}" is not the h1`);
    const steps = ((need('BreadcrumbList').itemListElement ?? []) as Json[]).map((step) => String(step.item));
    if (steps.length < 2 || pathOf(steps.at(-1)!) !== pathOf(page.canonicals[0] ?? '')) wrong('the breadcrumbs do not end at the page');
    for (const step of steps) if (!pages.has(pathOf(step))) wrong(`the breadcrumbs lead to ${step}, which is no page`);
  }
  for (const question of (typed('FAQPage')?.mainEntity ?? []) as Json[]) {
    const { text } = question.acceptedAnswer as Json;
    for (const words of [question.name, text]) if (!page.text.includes(flat(String(words)))) wrong(`the page does not show: ${String(words)}`);
  }
}

function checkTwin(page: Page) {
  const url = `${page.canonicals[0]}.md`;
  const text = read(pathOf(url));
  if (page.twin !== url) return fail('Markdown twin', page.path, `the head does not name ${url}`);
  if (!text) return fail('Markdown twin', page.path, `${url} does not exist`);
  if (!text.startsWith(`# ${page.headings.find(({ level }) => level === 1)?.text}\n`)) fail('Markdown twin', page.path, 'does not open with the title of the page');
  if (!text.includes(page.metas.get('description')!)) fail('Markdown twin', page.path, 'lacks the description');
}

const server = out === built ? (await import('../src/main')).handle : undefined;
const ask = (path: string) => server?.(new Request(`${origin}${path}`, { headers: { accept: '*/*', 'user-agent': 'Mozilla/5.0 (compatible; GPTBot/1.4; +https://openai.com/gptbot)' } }));

async function checkLinks(page: Page) {
  if (!page.links.some((href) => href.startsWith(family[0].url))) fail('family', page.path, `no link to ${family[0].url}`);
  for (const href of new Set(page.links)) {
    if (!URL.canParse(href, `${origin}${page.path}`)) {
      fail('links', page.path, `${href} is no address`);
      continue;
    }
    const url = new URL(href, `${origin}${page.path}`);
    if (url.origin !== origin) continue;
    const path = decodeURIComponent(url.pathname);
    const to = pages.get(path);
    if (to) {
      const anchor = decodeURIComponent(url.hash.slice(1));
      if (anchor && !to.ids.has(anchor)) fail('links', page.path, `${path} has no #${anchor}`);
      continue;
    }
    if (isFile(path)) continue;
    const status = (await ask(url.pathname))?.status ?? 404;
    if (status !== 200) fail('links', page.path, `${path} answers ${status}`);
  }
}

function checkReach() {
  const reached = new Set(['/']);
  for (const path of reached) {
    for (const href of pages.get(path)!.links) {
      if (!URL.canParse(href, `${origin}${path}`)) continue;
      const url = new URL(href, `${origin}${path}`);
      if (url.origin === origin && pages.has(decodeURIComponent(url.pathname))) reached.add(decodeURIComponent(url.pathname));
    }
  }
  for (const { path } of all) if (!reached.has(path)) fail('orphans', path, 'no chain of links leads to it from the first page');
}

async function checkSitemap() {
  const tomorrow = new Date(Date.now() + 86_400_000).toISOString().slice(0, 10);
  for (const page of listed) if (!sitemap.has(page.path)) fail('sitemap', page.path, 'is missing');
  for (const [path, { updated, languages }] of sitemap) {
    const page = pages.get(path);
    if (!page) fail('sitemap', path, 'is no page of the build');
    else if (!isOwn(page)) fail('sitemap', path, 'names another page as the original');
    else if (!isOpen(page)) fail('sitemap', path, 'is noindex');
    else if (!Bun.deepEquals(page.languages, languages)) fail('sitemap', path, 'does not name the languages that the page names');
    if (!/^\d{4}-\d{2}-\d{2}(T[\d:.]+(Z|[+-]\d{2}:\d{2}))?$/.test(updated) || updated > tomorrow) fail('sitemap', path, `lastmod is "${updated}"`);
    const answer = await ask(encodeURI(path));
    if (answer && (answer.status !== 200 || answer.headers.get('x-robots-tag')?.includes('noindex'))) fail('server', path, `answers ${answer.status} to a crawler`);
  }
}

function mayRead(robots: string, agent: string, path: string): boolean {
  const groups: { agents: string[]; rules: [boolean, string][] }[] = [];
  for (const line of robots.split('\n')) {
    const [, key = '', value = ''] = /^([a-z-]+)\s*:\s*([^#]*)/i.exec(line) ?? [];
    const last = groups.at(-1);
    if (/^user-agent$/i.test(key)) {
      if (!last || last.rules.length) groups.push({ agents: [value.trim().toLowerCase()], rules: [] });
      else last.agents.push(value.trim().toLowerCase());
    } else if (/^(dis)?allow$/i.test(key) && value.trim()) last?.rules.push([/^allow$/i.test(key), value.trim()]);
  }
  const named = groups.filter(({ agents }) => agents.includes(agent.toLowerCase()));
  const rules = (named.length ? named : groups.filter(({ agents }) => agents.includes('*'))).flatMap((group) => group.rules);
  const matches = rules.filter(([, rule]) => new RegExp(`^${rule.replace(/[.+?^{}()|[\]\\]/g, '\\$&').replaceAll('*', '.*')}`).test(path));
  const [strongest] = matches.sort(([a, one], [b, two]) => two.length - one.length || Number(b) - Number(a));
  return strongest?.[0] ?? true;
}

function checkRobots() {
  const robots = read('robots.txt');
  if (!robots.split('\n').includes(`Sitemap: ${origin}/sitemap.xml`)) fail('robots.txt', 'Sitemap', `is not ${origin}/sitemap.xml`);
  const technical = ['/api/search', '/__spa-fallback.html', ...globSync('**/*.data', { cwd: out }).slice(0, 1).map((file) => `/${file}`)];
  for (const agent of readers) {
    for (const path of [...sitemap.keys(), '/llms.txt', '/llms-full.txt', '/sitemap.xml', ...listed.flatMap(({ twin, metas }) => [twin, metas.get('og:image')].flatMap((url) => (url ? [pathOf(url)] : [])))]) {
      if (!mayRead(robots, agent, path)) fail('robots.txt', agent, `may not read ${path}`);
    }
  }
  for (const path of technical) if (mayRead(robots, '*', path)) fail('robots.txt', path, 'is open, and it is no page');
}

function checkGuide() {
  const guide = read('llms.txt');
  const wrong = (what: string) => fail('llms.txt', '/llms.txt', what);
  if (!guide) return wrong('does not exist');
  const [title, , quote] = guide.split('\n');
  if (title !== `# ${product!.name}` || guide.match(/^# /gm)?.length !== 1) wrong(`does not open with its one title "# ${product!.name}"`);
  if (quote !== `> ${product!.sentence.en}`) wrong('the quote under the title is not the one sentence');
  for (const part of ['Good for:', 'Not for:']) if (!guide.includes(`\n${part}\n\n- `)) wrong(`no list "${part}"`);
  if (!/\nInstall:\n\n- [^\n]*`[^`]+`/.test(guide)) wrong('no install line');
  if (/[—]/.test(guide)) wrong('a long dash');
  for (const line of guide.split('\n').filter((text) => text.startsWith('- ['))) if (!/^- \[[^\]]+\]\([^)]+\): \S.{15,}/.test(line)) wrong(`a link without a line of its own: ${line}`);
  const links = [...guide.matchAll(/\]\(([^)]+)\)/g)].map(([, url]) => url!);
  for (const url of links) if (url.startsWith(origin) && !isFile(pathOf(url)) && !pages.has(pathOf(url))) wrong(`${url} does not exist`);
  for (const page of listed.filter(isDocs)) if (tongueOf(page) === 'en' && !links.includes(`${page.canonicals[0]}.md`)) wrong(`does not name ${page.canonicals[0]}.md`);
  const last = guide.slice(guide.lastIndexOf('\n## ') + 1).trim().split('\n');
  const others = family.filter((one) => one !== product).map((one) => `- [${one.name}](${one.url}): ${one.sentence.en}`);
  if (last[0] !== '## Tools of the same family' || !Bun.deepEquals(last.slice(2), others)) wrong('does not end with the tools of the same family');
  const whole = read('llms-full.txt');
  for (const page of listed.filter(isDocs)) if (tongueOf(page) === 'en' && !whole.includes(`\nSource: ${page.canonicals[0]}\n`)) fail('llms.txt', '/llms-full.txt', `lacks ${page.path}`);
}

function checkFamily() {
  const readme = join(import.meta.dir, '../README.md');
  if (!readFileSync(readme, 'utf8').includes(product!.sentence.en)) fail('sentence', 'README.md', 'lacks the one sentence');
  for (const page of listed.filter(({ path }) => plain(path) === '/')) {
    const sentence = product!.sentence[tongueOf(page)];
    if (!page.metas.get('description')?.startsWith(sentence)) fail('sentence', page.path, 'the description does not open with the one sentence');
    if (!page.text.includes(sentence)) notes.push(`${page.path} does not show the one sentence in its text`);
  }
  const starts = listed.filter((page) => isDocs(page) && page.headings.some(({ text }) => together.some((title) => text.startsWith(title))));
  if (!starts.some((page) => tongueOf(page) === 'en')) fail('family', '/docs', `no page has the part "${together[0]}"`);
  for (const page of starts) {
    if (!page.text.includes(product!.sentence[tongueOf(page)])) fail('sentence', page.path, 'the first page of the docs lacks the one sentence');
    const twin = read(`${page.path}.md`);
    const part = together.map((title) => twin.split(`\n## ${title}\n`)[1]).find(Boolean) ?? '';
    const lines = part.split('\n').filter((line) => line.startsWith('- '));
    if (/^## /m.test(part)) fail('family', page.path, `"${together[0]}" is not the last part`);
    if (lines.length < 2) fail('family', page.path, `"${together[0]}" names ${lines.length} tools`);
    for (const line of lines) {
      const to = family.find((one) => one !== product && line.includes(`](${one.url}`));
      if (!to || line.replace(/\[[^\]]*\]\([^)]*\)/g, '').length < 40) fail('family', page.path, `no tool of the family with a sentence of its own: ${line}`);
      else if (!page.links.some((href) => href.startsWith(to.url))) fail('family', page.path, `the page does not link to ${to.url}`);
    }
  }
}

async function checkServer() {
  const types = { '/robots.txt': 'text/plain', '/sitemap.xml': 'xml', '/llms.txt': 'text/plain', '/llms-full.txt': 'text/plain' };
  const twins = listed.filter(isDocs).map((page) => [`${page.path}.md`, 'text/markdown'] as const);
  for (const [path, type] of [...Object.entries(types), ...twins]) {
    const answer = await ask(encodeURI(path));
    if (answer && (answer.status !== 200 || !answer.headers.get('content-type')?.includes(type))) fail('server', path, `answers ${answer.status} ${answer.headers.get('content-type')}`);
    if (answer && path.endsWith('.md') && answer.headers.get('link') !== `<${origin}${path.slice(0, -3)}>; rel="canonical"`) fail('server', path, 'does not name its page as the original');
  }
  const lost = await ask('/no-such-page');
  if (lost && lost.status !== 404) fail('server', '/no-such-page', `answers ${lost.status}`);
}

for (const page of all) {
  checkHead(page);
  checkLanguages(page);
  checkText(page);
  checkGraph(page);
  if (isDocs(page)) checkTwin(page);
  await checkLinks(page);
}
checkTwice('title', (page) => page.titles[0] ?? '');
checkTwice('description', (page) => page.metas.get('description') ?? '');
checkReach();
await checkSitemap();
checkRobots();
checkGuide();
checkFamily();
await checkServer();

const total = [...problems.values()].flat().length;
for (const [rule, found] of problems) console.error([`${rule}: ${found.length}`, ...found.map((line) => `  ${line}`)].join('\n'));
for (const note of notes) console.log(`note: ${note}`);
console.log(`find: ${product.name}, ${all.length} pages, ${sitemap.size} in the sitemap, ${total} problems`);
process.exitCode = total ? 1 : 0;
