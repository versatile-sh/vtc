import type { MetaDescriptor } from 'react-router';
import { member } from '../../src/family';
import { article, breadcrumbs, headTags, languagesOf, software } from '../../src/find';
import { prefix, type Lang } from './i18n';
import { site } from './site';

const { name, url: origin, sentence } = member(site.id);
const picture = { image: `${origin}/og.png`, imageAlt: site.picture };
const addressOf = (lang: Lang, path = '') => new URL(`${prefix(lang)}${path}`, origin).href;

/** The head of the landing page, which is written in both languages. Its description is the one sentence of the product. */
export function homeSeo(lang: Lang): MetaDescriptor[] {
  const { id, repo, systems, language, headline } = site;
  return headTags({
    ...picture,
    id,
    title: headline[lang],
    description: sentence[lang],
    url: addressOf(lang),
    locale: lang === 'en' ? 'en_US' : 'pt_BR',
    languages: languagesOf(addressOf),
    graph: [software({ id, tongue: lang, repo, systems, language, image: picture.image })],
  });
}

type Doc = { path: string; title: string; seoTitle?: string; description: string; updated: string };

/** The head of a page of the docs. Both of its addresses show the English text, so both name the English one as the original. */
export function docsSeo({ path, title, seoTitle = `${title} · ${name}`, description, updated }: Doc): MetaDescriptor[] {
  const { id } = site;
  const url = addressOf('en', path);
  const steps = [{ name, url: addressOf('en') }, { name: 'Docs', url: addressOf('en', '/docs') }, { name: title, url }];
  return headTags({
    ...picture,
    id,
    title: seoTitle,
    description,
    url,
    locale: 'en_US',
    markdown: `${url}.md`,
    article: { updated },
    graph: [article({ id, headline: title, description, url, language: 'en', updated, image: picture.image }), breadcrumbs(path === '/docs' ? steps.slice(0, 2) : steps)],
  });
}
