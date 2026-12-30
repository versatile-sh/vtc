import type { MetaDescriptor } from 'react-router';
import { family, member, organization, type FamilyId, type Tongue } from './family';

const crawlers = [
  'GPTBot',
  'OAI-SearchBot',
  'ChatGPT-User',
  'ClaudeBot',
  'Claude-SearchBot',
  'Claude-User',
  'PerplexityBot',
  'Perplexity-User',
  'Google-Extended',
  'Applebot-Extended',
  'Bingbot',
  'DuckAssistBot',
  'Meta-ExternalAgent',
  'MistralAI-User',
  'Amazonbot',
  'CCBot',
];
const closed = ['/api/', '/*.data$', '/__spa-fallback.html'];

/** The robots.txt of every site: everybody may read everything but the data that only the program of a page needs. */
export function robotsTxt(origin: string): string {
  const agents = ['*', ...crawlers].map((name) => `User-agent: ${name}`);
  return [...agents, 'Allow: /', ...closed.map((path) => `Disallow: ${path}`), '', `Sitemap: ${origin}/sitemap.xml`, ''].join('\n');
}

/** The address of a page in each language it is written in, and English for a reader of any other one. */
export const languagesOf = (url: (tongue: Tongue) => string): Record<string, string> => ({ en: url('en'), 'pt-BR': url('pt'), 'x-default': url('en') });

/** One address of the sitemap, with the day its text changed and its languages when there is more than one. */
export type Listed = { url: string; updated: string; languages?: Record<string, string> };

/** The sitemap of a site. */
export function sitemapXml(pages: readonly Listed[]): string {
  const rows = pages.map(({ url, updated, languages = {} }) => {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(updated)) throw new Error(`${url}: no date (YYYY-MM-DD) for the sitemap`);
    const links = Object.entries(languages).map(([tag, href]) => `<xhtml:link rel="alternate" hreflang="${tag}" href="${href}"/>`);
    return `<url><loc>${url}</loc><lastmod>${updated}</lastmod>${links.join('')}</url>`;
  });
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">\n${rows.join('\n')}\n</urlset>\n`;
}

/** What llms.txt says of a product: what it is good for, what it is not, how to install it and where its pages are. */
export type Guide = {
  id: FamilyId;
  repo: string;
  good: readonly string[];
  not: readonly string[];
  install: readonly string[];
  notes?: readonly string[];
  sections: readonly { title: string; pages: readonly { title: string; url: string; about: string }[] }[];
};

const bullets = (lines: readonly string[]) => [...lines.map((line) => `- ${line}`), ''];

/** The llms.txt of a site. It ends with the other tools of the family. */
export function llmsTxt({ id, repo, good, not, install, notes = [], sections }: Guide): string {
  const { name, url, sentence } = member(id);
  return [
    `# ${name}`,
    '',
    `> ${sentence.en}`,
    '',
    'Good for:',
    '',
    ...bullets(good),
    'Not for:',
    '',
    ...bullets(not),
    'Install:',
    '',
    ...bullets(install),
    `Source: ${repo}, MIT licence. Every page of the docs is also Markdown at its address plus \`.md\`, and all of them are in one file: ${url}/llms-full.txt`,
    '',
    ...notes.flatMap((note) => [note, '']),
    ...sections.flatMap(({ title, pages }) => [`## ${title}`, '', ...bullets(pages.map((page) => `[${page.title}](${page.url}): ${page.about}`))]),
    '## Tools of the same family',
    '',
    ...bullets(family.filter((one) => one.id !== id).map((one) => `[${one.name}](${one.url}): ${one.sentence.en}`)),
  ].join('\n');
}

/** The llms-full.txt of a site: every page in one file, each with the address it stands at. */
export const llmsFull = (pages: readonly { url: string; text: string }[]): string => pages.map(({ url, text }) => `${text.trim()}\n\nSource: ${url}\n`).join('\n---\n\n');

/** The header by which a Markdown twin names its page, so that a search engine does not list the text twice. */
export const twinHeaders =
  (origin: string) =>
  ({ path, status }: { path: string; status: number }): Record<string, string> =>
    status === 200 && path.endsWith('.md') ? { link: `<${origin}${path.slice(0, -3)}>; rel="canonical"` } : {};

const versatile = { '@id': organization['@id'] };

const website = (id: FamilyId) => {
  const { name, url, sentence } = member(id);
  return { '@type': 'WebSite', '@id': `${url}/#website`, url: `${url}/`, name, alternateName: [`Versatile ${name}`, new URL(url).host], description: sentence.en, inLanguage: ['en', 'pt-BR'], publisher: versatile };
};

/** The product as structured data: a program and its source code in one node, since only source code has a repository. */
export const software = ({ id, tongue, repo, systems, language, image }: { id: FamilyId; tongue: Tongue; repo: string; systems: string; language: string; image: string }) => {
  const { name, url, sentence } = member(id);
  return {
    '@type': ['SoftwareApplication', 'SoftwareSourceCode'],
    '@id': `${url}/#software`,
    name,
    description: sentence[tongue],
    url: `${url}/`,
    image,
    applicationCategory: 'DeveloperApplication',
    operatingSystem: systems,
    license: 'https://opensource.org/licenses/MIT',
    isAccessibleForFree: true,
    offers: { '@type': 'Offer', price: '0', priceCurrency: 'USD' },
    codeRepository: repo,
    programmingLanguage: language,
    sameAs: [repo],
    author: versatile,
    publisher: versatile,
  };
};

/** A page of the docs or a post as structured data, with the day its text changed. */
export const article = ({ id, type = 'TechArticle', headline, description, url, language, published, updated, image }: { id: FamilyId; type?: 'TechArticle' | 'BlogPosting'; headline: string; description: string; url: string; language: string; published?: string; updated: string; image: string }) => ({
  '@type': type,
  '@id': `${url}#article`,
  headline,
  description,
  url,
  mainEntityOfPage: url,
  inLanguage: language,
  image,
  ...(published ? { datePublished: published } : {}),
  dateModified: updated,
  isPartOf: { '@id': `${member(id).url}/#website` },
  author: versatile,
  publisher: versatile,
});

/** The way from the landing page to a page as structured data. */
export const breadcrumbs = (steps: readonly { name: string; url: string }[]) => ({
  '@type': 'BreadcrumbList',
  itemListElement: steps.map(({ name, url }, index) => ({ '@type': 'ListItem', position: index + 1, name, item: url })),
});

/** What the head of a page says. `url` is the canonical address; `languages` is empty for a page in one language. */
export type Head = {
  id: FamilyId;
  title: string;
  description: string;
  url: string;
  locale: 'en_US' | 'pt_BR';
  image: string;
  imageAlt: string;
  languages?: Record<string, string>;
  markdown?: string;
  article?: { published?: string; updated: string };
  hidden?: boolean;
  graph?: readonly object[];
};

/** The tags of the head of a page, the same ones on every site. The structured data always holds Versatile and the site. */
export function headTags({ id, title, description, url, locale, image, imageAlt, languages = {}, markdown, article: dates, hidden = false, graph = [] }: Head): MetaDescriptor[] {
  const link = (rel: string, attributes: Record<string, string>) => ({ tagName: 'link', rel, ...attributes });
  return [
    { title },
    { name: 'description', content: description },
    { name: 'robots', content: hidden ? 'noindex, follow' : 'index, follow, max-image-preview:large' },
    link('canonical', { href: url }),
    ...Object.entries(languages).map(([hrefLang, href]) => link('alternate', { hrefLang, href })),
    ...(markdown ? [link('alternate', { type: 'text/markdown', href: markdown })] : []),
    { property: 'og:type', content: dates ? 'article' : 'website' },
    { property: 'og:site_name', content: member(id).name },
    { property: 'og:title', content: title },
    { property: 'og:description', content: description },
    { property: 'og:url', content: url },
    { property: 'og:locale', content: locale },
    { property: 'og:image', content: image },
    { property: 'og:image:width', content: '1200' },
    { property: 'og:image:height', content: '630' },
    { property: 'og:image:alt', content: imageAlt },
    ...(dates?.published ? [{ property: 'article:published_time', content: dates.published }] : []),
    ...(dates ? [{ property: 'article:modified_time', content: dates.updated }] : []),
    { name: 'twitter:card', content: 'summary_large_image' },
    { name: 'twitter:title', content: title },
    { name: 'twitter:description', content: description },
    { name: 'twitter:image', content: image },
    { name: 'twitter:image:alt', content: imageAlt },
    { 'script:ld+json': { '@context': 'https://schema.org', '@graph': [organization, website(id), ...graph] } },
  ];
}
